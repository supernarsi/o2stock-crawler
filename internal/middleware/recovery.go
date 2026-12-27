package middleware

import (
	"log/slog"
	"net/http"
	"runtime/debug"

	"o2stock-crawler/api"
)

// RecoveryMiddleware 捕获处理器 panic，写入结构化错误日志并返回统一 JSON 500。
func RecoveryMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				slog.ErrorContext(r.Context(), "http handler panic",
					slog.String("module", "http"),
					slog.String("method", r.Method),
					slog.String("path", r.URL.Path),
					slog.String("request_id", w.Header().Get(RequestIDHeader)),
					slog.String("stack", string(debug.Stack())),
				)
				WriteJSONStatus(w, http.StatusInternalServerError, api.Error(http.StatusInternalServerError, "internal server error"))
			}
		}()
		next(w, r)
	}
}
