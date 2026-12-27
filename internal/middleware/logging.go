package middleware

import (
	"log/slog"
	"net"
	"net/http"
	"time"
)

type responseRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (rw *responseRecorder) WriteHeader(code int) {
	rw.status = code
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *responseRecorder) Write(b []byte) (int, error) {
	n, err := rw.ResponseWriter.Write(b)
	rw.bytes += n
	return n, err
}

func Logging(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &responseRecorder{ResponseWriter: w, status: http.StatusOK}
		next(rec, r)
		dur := time.Since(start)

		reqURL := r.URL.Path
		if r.URL.RawQuery != "" {
			reqURL += "?" + r.URL.RawQuery
		}

		attrs := []slog.Attr{
			slog.String("module", "http"),
			slog.String("method", r.Method),
			slog.String("path", reqURL),
			slog.Int("status", rec.status),
			slog.Int("bytes", rec.bytes),
			slog.Int64("duration_ms", dur.Milliseconds()),
		}
		if client := MustGetClient(r.Context()); client != nil {
			if len(client.IP) > 0 {
				attrs = append(attrs, slog.String("client_ip", net.IP(client.IP).String()))
			}
			if client.OS != 0 {
				attrs = append(attrs, slog.Int("client_os", client.OS))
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
		slog.LogAttrs(r.Context(), level, "http request", attrs...)
	}
}
