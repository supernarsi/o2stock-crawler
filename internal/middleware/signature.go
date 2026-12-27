package middleware

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"o2stock-crawler/api"
	"o2stock-crawler/internal/db"
)

const (
	maxSignatureBodyBytes = 2 << 20 // 2MB
	maxNonceCacheEntries  = 100000
	nonceExpiration       = 10 * time.Minute
)

var (
	errNonceReused = errors.New("nonce reused")
	errNonceFull   = errors.New("nonce cache full")
)

type nonceEntry struct {
	key   [sha256.Size]byte
	added time.Time
}

// NonceCache 在同一把锁内判重、限容、写入。固定长度键避免保留大请求头。
type NonceCache struct {
	mu    sync.Mutex
	seen  map[[sha256.Size]byte]struct{}
	queue []nonceEntry
}

// 按写入顺序淘汰，满载时只检查队首，不扫描所有活跃记录。调用方持锁。
func (c *NonceCache) expire(now time.Time, ttl time.Duration) {
	for len(c.queue) > 0 && now.Sub(c.queue[0].added) >= ttl {
		delete(c.seen, c.queue[0].key)
		c.queue = c.queue[1:]
	}
}

func (c *NonceCache) tryAdd(nonce string) error {
	key := sha256.Sum256([]byte(nonce))
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	c.expire(now, nonceExpiration)
	if _, ok := c.seen[key]; ok {
		return errNonceReused
	}
	if len(c.seen) >= maxNonceCacheEntries {
		return errNonceFull
	}
	if c.seen == nil {
		c.seen = make(map[[sha256.Size]byte]struct{})
	}
	c.seen[key] = struct{}{}
	c.queue = append(c.queue, nonceEntry{key: key, added: now})
	return nil
}

func (c *NonceCache) Add(nonce string) { _ = c.tryAdd(nonce) }

func (c *NonceCache) Exists(nonce string) bool {
	key := sha256.Sum256([]byte(nonce))
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expire(time.Now(), nonceExpiration)
	_, ok := c.seen[key]
	return ok
}

// Cleanup 保留兼容入口。正常读写时已按需回收，无需后台协程。
func (c *NonceCache) Cleanup(expiration time.Duration) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for range ticker.C {
		c.mu.Lock()
		c.expire(time.Now(), expiration)
		c.mu.Unlock()
	}
}

// SignatureMiddleware 创建一次，供同一服务的所有路由共用缓存。
func SignatureMiddleware(cfg *db.Config) Middleware {
	return signatureMiddleware(cfg, &NonceCache{})
}

func signatureMiddleware(cfg *db.Config, cache *NonceCache) Middleware {
	return func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !cfg.EnableSignature {
				next(w, r)
				return
			}

			// Debug bypass：仅在 DEBUG=true 且配置了 SignatureDebugKey 时允许跳过
			if cfg.Debug && cfg.SignatureDebugKey != "" && r.Header.Get("x-debug") == cfg.SignatureDebugKey {
				slog.DebugContext(r.Context(), "signature verification skipped by debug header",
					slog.String("module", "signature"),
					slog.String("path", r.URL.Path),
				)
				next(w, r)
				return
			}

			// 1. Check headers
			sig := r.Header.Get("x-signature")
			tsStr := r.Header.Get("x-timestamp")
			nonce := r.Header.Get("x-nonce")

			if sig == "" || tsStr == "" || nonce == "" {
				slog.WarnContext(r.Context(), "signature verification failed: missing headers",
					slog.String("module", "signature"),
					slog.String("path", r.URL.Path),
				)
				WriteJSONStatus(w, http.StatusUnauthorized, api.Error(http.StatusUnauthorized, "Missing signature headers"))
				return
			}

			// 2. Validate timestamp
			ts, err := strconv.ParseInt(tsStr, 10, 64)
			if err != nil {
				slog.WarnContext(r.Context(), "signature verification failed: invalid timestamp",
					slog.String("module", "signature"),
					slog.String("path", r.URL.Path),
				)
				WriteJSONStatus(w, http.StatusUnauthorized, api.Error(http.StatusUnauthorized, "Invalid timestamp"))
				return
			}
			now := time.Now().Unix()
			if ts < now-300 || ts > now+300 { // +/- 5 minutes
				slog.WarnContext(r.Context(), "signature verification failed: timestamp expired",
					slog.String("module", "signature"),
					slog.String("path", r.URL.Path),
					slog.Int64("timestamp", ts),
				)
				WriteJSONStatus(w, http.StatusUnauthorized, api.Error(http.StatusUnauthorized, "Timestamp expired"))
				return
			}

			// 3. Validate nonce
			if len(nonce) < 16 {
				slog.WarnContext(r.Context(), "signature verification failed: nonce too short",
					slog.String("module", "signature"),
					slog.String("path", r.URL.Path),
				)
				WriteJSONStatus(w, http.StatusUnauthorized, api.Error(http.StatusUnauthorized, "Nonce too short"))
				return
			}
			// 4. Read body with size limit
			var bodyBytes []byte
			if r.Body != nil {
				limited := http.MaxBytesReader(w, r.Body, maxSignatureBodyBytes)
				bodyBytes, err = io.ReadAll(limited)
				if err != nil {
					var maxErr *http.MaxBytesError
					if errors.As(err, &maxErr) {
						slog.WarnContext(r.Context(), "signature verification failed: request body too large",
							slog.String("module", "signature"),
							slog.String("path", r.URL.Path),
						)
						WriteJSONStatus(w, http.StatusRequestEntityTooLarge, api.Error(http.StatusRequestEntityTooLarge, "Request body too large"))
						return
					}
					slog.ErrorContext(r.Context(), "signature verification failed: read body error",
						slog.String("module", "signature"),
						slog.String("path", r.URL.Path),
						slog.Any("err", err),
					)
					WriteJSONStatus(w, http.StatusInternalServerError, api.Error(http.StatusInternalServerError, "Failed to read body"))
					return
				}
				r.Body = io.NopCloser(bytes.NewBuffer(bodyBytes)) // Restore body
			}

			// 5. Calculate digest: Method + RequestURI + Timestamp + Nonce + Body Digest
			bodyHash := sha256.Sum256(bodyBytes)
			bodyDigest := hex.EncodeToString(bodyHash[:])
			raw := fmt.Sprintf("%s%s%s%s%s", r.Method, r.URL.RequestURI(), tsStr, nonce, bodyDigest)

			// 6. Calculate HMAC
			mac := hmac.New(sha256.New, []byte(cfg.SignatureSecret))
			mac.Write([]byte(raw))
			expectedSig := hex.EncodeToString(mac.Sum(nil))

			if !hmac.Equal([]byte(sig), []byte(expectedSig)) {
				slog.WarnContext(r.Context(), "signature verification failed: digest mismatch",
					slog.String("module", "signature"),
					slog.String("method", r.Method),
					slog.String("path", r.URL.Path),
				)
				WriteJSONStatus(w, http.StatusUnauthorized, api.Error(http.StatusUnauthorized, "Invalid signature"))
				return
			}

			// 只有通过验签的请求才占用缓存。不能淘汰仍在有效期内的 nonce。
			if err := cache.tryAdd(nonce); err != nil {
				if errors.Is(err, errNonceFull) {
					WriteJSONStatus(w, http.StatusServiceUnavailable, api.Error(http.StatusServiceUnavailable, "Service temporarily unavailable"))
					return
				}
				WriteJSONStatus(w, http.StatusUnauthorized, api.Error(http.StatusUnauthorized, "Nonce reused"))
				return
			}
			next(w, r)
		}
	}
}
