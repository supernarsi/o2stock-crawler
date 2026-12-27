package middleware

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"o2stock-crawler/internal/db"
)

func TestSignatureMiddleware(t *testing.T) {
	secret := "test-secret"
	cfg := &db.Config{
		EnableSignature:   true,
		SignatureSecret:   secret,
		SignatureDebugKey: "42",
	}

	handler := SignatureMiddleware(cfg)(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK"))
	})

	t.Run("Valid Signature", func(t *testing.T) {
		nonce := "1234567890123456"
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		body := []byte(`{"foo":"bar"}`)

		req := httptest.NewRequest("POST", "/test?q=1", bytes.NewBuffer(body))

		bodyHash := sha256.Sum256(body)
		bodyDigest := hex.EncodeToString(bodyHash[:])
		raw := fmt.Sprintf("%s%s%s%s%s", "POST", "/test?q=1", ts, nonce, bodyDigest)

		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(raw))
		sig := hex.EncodeToString(mac.Sum(nil))

		req.Header.Set("x-signature", sig)
		req.Header.Set("x-timestamp", ts)
		req.Header.Set("x-nonce", nonce)

		w := httptest.NewRecorder()
		handler(w, req)

		if w.Code != http.StatusOK {
			t.Errorf("Expected 200 OK, got %d", w.Code)
		}
	})

	t.Run("Invalid Signature", func(t *testing.T) {
		nonce := "1234567890123459"
		ts := strconv.FormatInt(time.Now().Unix(), 10)

		req := httptest.NewRequest("GET", "/test", nil)

		req.Header.Set("x-signature", "invalid")
		req.Header.Set("x-timestamp", ts)
		req.Header.Set("x-nonce", nonce)

		w := httptest.NewRecorder()
		handler(w, req)

		if w.Code != http.StatusUnauthorized || !bytes.Contains(w.Body.Bytes(), []byte("Invalid signature")) {
			t.Errorf("Expected 401 Unauthorized, got %d", w.Code)
		}
	})

	t.Run("Expired Timestamp", func(t *testing.T) {
		nonce := "1234567890123457"
		ts := strconv.FormatInt(time.Now().Add(-10*time.Minute).Unix(), 10)

		req := httptest.NewRequest("GET", "/test", nil)
		req.Header.Set("x-signature", "dummy")
		req.Header.Set("x-timestamp", ts)
		req.Header.Set("x-nonce", nonce)

		w := httptest.NewRecorder()
		handler(w, req)

		if w.Code != http.StatusUnauthorized {
			t.Errorf("Expected 401 Unauthorized, got %d", w.Code)
		}
	})

	t.Run("Debug Bypass Enabled When Debug True", func(t *testing.T) {
		debugCfg := *cfg
		debugCfg.Debug = true
		debugHandler := SignatureMiddleware(&debugCfg)(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		})

		req := httptest.NewRequest("GET", "/test", nil)
		req.Header.Set("x-debug", debugCfg.SignatureDebugKey)

		w := httptest.NewRecorder()
		debugHandler(w, req)

		if w.Code != http.StatusOK {
			t.Errorf("Expected 200 OK when Debug=true, got %d", w.Code)
		}
	})

	t.Run("Debug Bypass Rejected When Debug False", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/test", nil)
		req.Header.Set("x-debug", cfg.SignatureDebugKey)

		w := httptest.NewRecorder()
		handler(w, req)

		if w.Code != http.StatusUnauthorized {
			t.Errorf("Expected 401 Unauthorized when Debug=false, got %d", w.Code)
		}
	})

	t.Run("Nonce Replay", func(t *testing.T) {
		nonce := "1234567890123458"
		ts := strconv.FormatInt(time.Now().Unix(), 10)

		// 1st Request (Valid)
		req1 := httptest.NewRequest("GET", "/test", nil)

		bodyHash := sha256.Sum256(nil)
		bodyDigest := hex.EncodeToString(bodyHash[:])
		raw := fmt.Sprintf("%s%s%s%s%s", "GET", "/test", ts, nonce, bodyDigest)

		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(raw))
		sig := hex.EncodeToString(mac.Sum(nil))

		req1.Header.Set("x-signature", sig)
		req1.Header.Set("x-timestamp", ts)
		req1.Header.Set("x-nonce", nonce)

		w1 := httptest.NewRecorder()
		handler(w1, req1)
		if w1.Code != http.StatusOK {
			t.Fatalf("First request failed: %d", w1.Code)
		}

		// 2nd Request (Replay)
		req2 := httptest.NewRequest("GET", "/test", nil)
		req2.Header.Set("x-signature", sig)
		req2.Header.Set("x-timestamp", ts)
		req2.Header.Set("x-nonce", nonce)

		w2 := httptest.NewRecorder()
		handler(w2, req2)
		if w2.Code != http.StatusUnauthorized {
			t.Errorf("Expected 401 Unauthorized for replay, got %d", w2.Code)
		}
	})
}

func TestNonceCacheConcurrent(t *testing.T) {
	var cache NonceCache
	var wg sync.WaitGroup
	var accepted atomic.Int32
	for i := 0; i < 64; i++ {
		wg.Go(func() {
			if err := cache.tryAdd("test-nonce"); err == nil {
				accepted.Add(1)
			} else if err != errNonceReused {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if accepted.Load() != 1 {
		t.Fatalf("accepted %d", accepted.Load())
	}
}

func TestNonceCacheCapacity(t *testing.T) {
	var c NonceCache
	for i := 0; i < maxNonceCacheEntries; i++ {
		if err := c.tryAdd(strconv.Itoa(i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.tryAdd("overflow"); err != errNonceFull || c.Exists("overflow") {
		t.Fatalf("cache not bounded: %v", err)
	}
	c.queue[0].added = time.Now().Add(-nonceExpiration)
	if err := c.tryAdd("new"); err != nil || c.Exists("0") || !c.Exists("1") {
		t.Fatalf("invalid eviction: %v", err)
	}
}

func TestRejectedRequestsDoNotConsumeNonce(t *testing.T) {
	cfg := &db.Config{EnableSignature: true, SignatureSecret: "test"}
	var c NonceCache
	h := signatureMiddleware(cfg, &c)(func(http.ResponseWriter, *http.Request) { t.Fatal("unexpected dispatch") })
	const nonce = "test-rejected-nonce"
	for _, tc := range []struct{ size, status int }{{0, 401}, {maxSignatureBodyBytes + 1, 413}} {
		r := httptest.NewRequest("POST", "/test", bytes.NewReader(make([]byte, tc.size)))
		r.Header.Set("x-signature", "invalid")
		r.Header.Set("x-timestamp", strconv.FormatInt(time.Now().Unix(), 10))
		r.Header.Set("x-nonce", nonce)
		w := httptest.NewRecorder()
		h(w, r)
		if w.Code != tc.status || c.Exists(nonce) || w.Result().Header.Get("Content-Type") != "application/json; charset=utf-8" {
			t.Fatalf("status=%d cached=%v", w.Code, c.Exists(nonce))
		}
	}
}
