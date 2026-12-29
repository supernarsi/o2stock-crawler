package middleware

import (
	"bytes"
	"context"
	stdjson "encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"o2stock-crawler/api"
)

func TestRouter_OptionsPreflightNotBlockedByMethodCheck(t *testing.T) {
	router := NewRouter(CORS)
	router.RegisterAPI("/login", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}, http.MethodPost)

	mux := http.NewServeMux()
	router.Apply(mux)

	req := httptest.NewRequest(http.MethodOptions, "/login", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204 for OPTIONS preflight, got %d", w.Code)
	}
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("expected Access-Control-Allow-Origin=*, got %q", got)
	}
}

func TestAPIError_DefaultsZeroCodeToStatus(t *testing.T) {
	h := API(func(r *http.Request) (any, *APIError) {
		return nil, &APIError{Status: http.StatusBadRequest, Msg: "bad input"}
	})

	req := httptest.NewRequest(http.MethodPost, "/test", nil)
	w := httptest.NewRecorder()
	h(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d", w.Code)
	}
	var resp api.Response
	if err := stdjson.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response failed: %v", err)
	}
	if resp.Code != http.StatusBadRequest {
		t.Fatalf("expected non-zero error code %d, got %d", http.StatusBadRequest, resp.Code)
	}
}

func TestRecoveryMiddleware_CatchesPanic(t *testing.T) {
	h := RecoveryMiddleware(func(w http.ResponseWriter, r *http.Request) {
		panic("boom")
	})

	req := httptest.NewRequest(http.MethodGet, "/panic", nil)
	w := httptest.NewRecorder()
	h(w, req)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected status 500, got %d", w.Code)
	}
}

func TestMustGetClient_ReturnsZeroStructWhenMissing(t *testing.T) {
	c := MustGetClient(context.Background())
	if c == nil {
		t.Fatal("expected non-nil zero Client when absent from context")
	}
}

func TestDecodeJSONBody_RejectsOversizePayload(t *testing.T) {
	huge := bytes.Repeat([]byte("a"), maxJSONBodyBytes+10)
	req := httptest.NewRequest(http.MethodPost, "/test", bytes.NewReader(huge))
	var out map[string]any
	if err := DecodeJSONBody(req, &out); err == nil {
		t.Fatal("expected error for oversize JSON body")
	}
}

func TestHTTPLogExcludesQuery(t *testing.T) {
	var b bytes.Buffer
	prev := slog.Default()
	defer slog.SetDefault(prev)
	slog.SetDefault(slog.New(slog.NewJSONHandler(&b, nil)))
	h := RequestIDMiddleware(ClientMiddleware(Logging(func(w http.ResponseWriter, r *http.Request) {
		SetClientUserID(r.Context(), 42)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})))
	req := httptest.NewRequest("GET", "/players?secret=PRIVATE_QUERY", nil)
	req.Header.Set("X-Request-Id", "req-test-01")
	req.Header.Set("x-app-version", "1.2.2")
	req.RemoteAddr = "127.0.0.1:12345"
	w := httptest.NewRecorder()
	h(w, req)
	out := b.String()
	for _, want := range []string{`"msg":"http_request"`, `"method":"GET"`, `"path":"/players"`, `"status":200`, `"latency_ms":`, `"client_ip":"127.0.0.1"`, `"user_id":42`, `"app_version":"1.2.2"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in log output, got: %s", want, out)
		}
	}
	if w.Header().Get(RequestIDHeader) != "req-test-01" {
		t.Fatalf("expected X-Request-Id header preserved, got %q", w.Header().Get(RequestIDHeader))
	}
	if strings.Contains(out, "PRIVATE_QUERY") {
		t.Fatalf("query leaked into log output: %s", out)
	}
}
