package main

import (
	"net/http/httptest"
	"strings"
	"testing"

	"o2stock-crawler/internal/db"
)

func TestValidateAPISecrets(t *testing.T) {
	for _, tc := range []struct {
		cfg   db.Config
		valid bool
	}{
		{db.Config{}, false},
		{db.Config{Debug: true}, true},
		{db.Config{JWTSecret: "default_secret"}, false},
		{db.Config{JWTSecret: "CHANGE_ME_STRONG_JWT_SECRET"}, false},
		{db.Config{JWTSecret: "fixture", EnableSignature: true, SignatureSecret: "default_sig_secret"}, false},
		{db.Config{JWTSecret: "fixture", EnableSignature: true, SignatureSecret: "CHANGE_ME_STRONG_SIGN_SECRET"}, false},
		{db.Config{JWTSecret: "fixture"}, true},
		{db.Config{JWTSecret: "fixture", EnableSignature: true, SignatureSecret: "fixture2"}, true},
	} {
		if err := validateAPISecrets(&tc.cfg); (err == nil) != tc.valid {
			t.Errorf("want valid=%v got %v", tc.valid, err)
		}
	}
}

func TestAPIRouting(t *testing.T) {
	h := newAPIHandler(&db.DB{}, &db.Config{EnableSignature: true})
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/healthz", 200}, {"OPTIONS", "/login", 204}, {"POST", "/login", 401},
		{"GET", "/login", 405}, {"GET", "/unknown", 404}, {"GET", "/u-players", 401},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("X-Request-Id", "test-request")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		res := w.Result()
		if res.StatusCode != tc.status || res.Header.Get("X-Request-Id") != "test-request" ||
			(tc.status >= 400 && !strings.HasPrefix(res.Header.Get("Content-Type"), "application/json")) {
			t.Errorf("%+v got %d %v", tc, res.StatusCode, res.Header)
		}
	}
}
