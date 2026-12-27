package middleware

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strings"

	"o2stock-crawler/internal/logger"
)

const RequestIDHeader = "X-Request-Id"

// RequestIDMiddleware 透传或生成请求追踪 ID，写入响应头与 context。
func RequestIDMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		reqID := strings.TrimSpace(r.Header.Get(RequestIDHeader))
		if reqID == "" || len(reqID) > 64 {
			reqID = generateRequestID()
		}
		w.Header().Set(RequestIDHeader, reqID)
		ctx := logger.WithRequestID(r.Context(), reqID)
		next(w, r.WithContext(ctx))
	}
}

func generateRequestID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "req-fallback"
	}
	return hex.EncodeToString(b[:])
}
