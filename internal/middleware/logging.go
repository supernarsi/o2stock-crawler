package middleware

import (
	"log/slog"
	"net"
	"net/http"
	"time"
)

type responseRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (rw *responseRecorder) WriteHeader(code int) {
	if !rw.wroteHeader {
		rw.status = code
		rw.wroteHeader = true
	}
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *responseRecorder) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}

func Logging(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &responseRecorder{ResponseWriter: w, status: http.StatusOK}
		next(rec, r)
		dur := time.Since(start)
		latencyMs := float64(dur.Microseconds()) / 1000.0

		attrs := []slog.Attr{
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Int("status", rec.status),
			slog.Float64("latency_ms", latencyMs),
		}
		if client := MustGetClient(r.Context()); client != nil {
			if len(client.IP) > 0 {
				attrs = append(attrs, slog.String("client_ip", net.IP(client.IP).String()))
			}
			if client.UserID > 0 {
				attrs = append(attrs, slog.Uint64("user_id", uint64(client.UserID)))
			}
			if client.AppVersion != "" {
				attrs = append(attrs, slog.String("app_version", client.AppVersion))
			}
		}

		level := slog.LevelInfo
		switch {
		case rec.status >= http.StatusInternalServerError:
			level = slog.LevelError
		case rec.status >= http.StatusBadRequest:
			level = slog.LevelWarn
		}
		slog.LogAttrs(r.Context(), level, "http_request", attrs...)
	}
}
