package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"o2stock-crawler/internal/db"
	"o2stock-crawler/internal/service"

	"github.com/golang-jwt/jwt/v5"
)

func TestAuthMiddleware_UnauthorizedReturnsHTTP401(t *testing.T) {
	cfg := &db.Config{JWTSecret: "unit-test-secret"}
	ctl := &AuthController{
		authService: service.NewAuthService(nil, cfg),
	}

	called := false
	h := ctl.Middleware(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})

	cases := []struct {
		name   string
		header string
	}{
		{"missing header", ""},
		{"bad scheme", "Basic abc"},
		{"invalid token", "Bearer not-a-jwt"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			called = false
			req := httptest.NewRequest(http.MethodGet, "/u-players", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			w := httptest.NewRecorder()
			h(w, req)

			if called {
				t.Fatalf("handler should not be called on auth failure")
			}
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("expected HTTP 401, got %d", w.Code)
			}
		})
	}
}

func TestAuthMiddleware_ExpiredTokenWithinGracePeriodRefreshesCleanly(t *testing.T) {
	cfg := &db.Config{JWTSecret: "unit-test-secret"}
	ctl := &AuthController{
		authService: service.NewAuthService(nil, cfg),
	}

	expiredClaims := service.UserClaims{
		UserID: 42,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(-2 * time.Hour)),
			IssuedAt:  jwt.NewNumericDate(time.Now().Add(-8 * 24 * time.Hour)),
			Issuer:    "o2stock-api",
		},
	}
	tokenStr, err := jwt.NewWithClaims(jwt.SigningMethodHS256, expiredClaims).SignedString([]byte(cfg.JWTSecret))
	if err != nil {
		t.Fatal(err)
	}

	var gotUID uint
	h := ctl.Middleware(func(w http.ResponseWriter, r *http.Request) {
		uid, ok := GetUserIDFromContext(r.Context())
		if !ok {
			t.Fatalf("expected user id in context")
		}
		gotUID = uid
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/u-players", nil)
	req.Header.Set("Authorization", "Bearer "+tokenStr)
	w := httptest.NewRecorder()
	h(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 after grace refresh, got %d", w.Code)
	}
	if gotUID != 42 {
		t.Fatalf("expected uid=42, got %d", gotUID)
	}
	if w.Header().Get("X-New-Token") == "" {
		t.Fatalf("expected X-New-Token header to be set")
	}
}
