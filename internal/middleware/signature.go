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
	"o2stock-crawler/api"
	"o2stock-crawler/internal/db"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxSignatureBodyBytes = 2 << 20 // 2MB
	maxNonceCacheEntries  = 100000
	nonceExpiration       = 10 * time.Minute
)

// NonceCache prevents replay attacks by storing recent nonces.
type NonceCache struct {
	cache sync.Map
	count atomic.Int64
}

func (c *NonceCache) Add(nonce string) {
	if c.count.Load() >= maxNonceCacheEntries {
		c.evictExpired(nonceExpiration)
	}
	if _, loaded := c.cache.LoadOrStore(nonce, time.Now()); !loaded {
		c.count.Add(1)
	}
}

func (c *NonceCache) Exists(nonce string) bool {
	v, ok := c.cache.Load(nonce)
	if !ok {
		return false
	}
	if t, ok := v.(time.Time); ok && time.Since(t) > nonceExpiration {
		if _, deleted := c.cache.LoadAndDelete(nonce); deleted {
			c.count.Add(-1)
		}
		return false
	}
	return true
}

func (c *NonceCache) evictExpired(expiration time.Duration) {
	now := time.Now()
	c.cache.Range(func(key, value any) bool {
		if t, ok := value.(time.Time); ok && now.Sub(t) > expiration {
			if _, deleted := c.cache.LoadAndDelete(key); deleted {
				c.count.Add(-1)
			}
		}
		return true
	})
}

// Cleanup removes expired nonces periodically.
func (c *NonceCache) Cleanup(expiration time.Duration) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for range ticker.C {
		c.evictExpired(expiration)
	}
}

var (
	nonceCache       = &NonceCache{}
	nonceCleanupOnce sync.Once
)

func ensureNonceCleanupStarted() {
	nonceCleanupOnce.Do(func() {
		go nonceCache.Cleanup(nonceExpiration)
	})
}

// SignatureMiddleware creates a new signature verification middleware.
func SignatureMiddleware(cfg *db.Config) Middleware {
	ensureNonceCleanupStarted()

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
				w.WriteHeader(http.StatusUnauthorized)
				writeJSON(w, api.Error(http.StatusUnauthorized, "Missing signature headers"))
				return
			}

			// 2. Validate timestamp
			ts, err := strconv.ParseInt(tsStr, 10, 64)
			if err != nil {
				slog.WarnContext(r.Context(), "signature verification failed: invalid timestamp",
					slog.String("module", "signature"),
					slog.String("path", r.URL.Path),
				)
				w.WriteHeader(http.StatusUnauthorized)
				writeJSON(w, api.Error(http.StatusUnauthorized, "Invalid timestamp"))
				return
			}
			now := time.Now().Unix()
			if now-ts > 300 || ts-now > 300 { // +/- 5 minutes
				slog.WarnContext(r.Context(), "signature verification failed: timestamp expired",
					slog.String("module", "signature"),
					slog.String("path", r.URL.Path),
					slog.Int64("timestamp", ts),
				)
				w.WriteHeader(http.StatusUnauthorized)
				writeJSON(w, api.Error(http.StatusUnauthorized, "Timestamp expired"))
				return
			}

			// 3. Validate nonce
			if len(nonce) < 16 {
				slog.WarnContext(r.Context(), "signature verification failed: nonce too short",
					slog.String("module", "signature"),
					slog.String("path", r.URL.Path),
				)
				w.WriteHeader(http.StatusUnauthorized)
				writeJSON(w, api.Error(http.StatusUnauthorized, "Nonce too short"))
				return
			}
			if nonceCache.Exists(nonce) {
				slog.WarnContext(r.Context(), "signature verification failed: nonce reused",
					slog.String("module", "signature"),
					slog.String("path", r.URL.Path),
				)
				w.WriteHeader(http.StatusUnauthorized)
				writeJSON(w, api.Error(http.StatusUnauthorized, "Nonce reused"))
				return
			}
			nonceCache.Add(nonce)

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
						w.WriteHeader(http.StatusRequestEntityTooLarge)
						writeJSON(w, api.Error(http.StatusRequestEntityTooLarge, "Request body too large"))
						return
					}
					slog.ErrorContext(r.Context(), "signature verification failed: read body error",
						slog.String("module", "signature"),
						slog.String("path", r.URL.Path),
						slog.Any("err", err),
					)
					w.WriteHeader(http.StatusInternalServerError)
					writeJSON(w, api.Error(http.StatusInternalServerError, "Failed to read body"))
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
				w.WriteHeader(http.StatusUnauthorized)
				writeJSON(w, api.Error(http.StatusUnauthorized, "Invalid signature"))
				return
			}

			next(w, r)
		}
	}
}
