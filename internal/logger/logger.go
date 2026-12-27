package logger

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"os"
	"slices"
	"strings"
)

type requestIDKey struct{}

// Init 初始化全局 slog 日志系统并桥接标准库 log 包。
// 返回 cleanup 函数供 main defer 调用（释放 journald socket 连接）。
func Init(cfg Config) (func(), string, error) {
	cleanup := func() {}
	useJournald := false
	var jw journalWriter

	switch cfg.Sink {
	case SinkJournald:
		w, err := openJournalWriter()
		if err != nil {
			return cleanup, SinkStdout, fmt.Errorf("open journald socket: %w", err)
		}
		jw = w
		useJournald = true
	case SinkAuto:
		if w, err := openJournalWriter(); err == nil {
			jw = w
			useJournald = true
		}
	case SinkStdout:
		useJournald = false
	}

	var handler slog.Handler
	activeSink := SinkStdout

	if useJournald {
		activeSink = SinkJournald
		jh := newJournaldHandler(jw, cfg)
		cleanup = func() { _ = jw.Close() }

		// 在交互式终端执行 CLI 时默认同时输出到 stderr，方便人工即时查看且同步进入 journalctl；
		// 在 systemd/crontab 非终端运行时仅写 journald，避免与 StandardOutput=journal 重复。
		alsoStderr := cfg.AlsoStderr
		if !cfg.alsoSet {
			alsoStderr = isTerminal(os.Stderr)
		}
		if alsoStderr {
			handler = &teeHandler{handlers: []slog.Handler{jh, newStreamHandler(cfg, os.Stderr)}}
		} else {
			handler = jh
		}
	} else {
		handler = newStreamHandler(cfg, os.Stdout)
	}

	baseAttrs := make([]slog.Attr, 0, 2)
	if !useJournald && cfg.App != "" {
		baseAttrs = append(baseAttrs, slog.String("app", cfg.App))
	}
	if !useJournald && cfg.Version != "" {
		baseAttrs = append(baseAttrs, slog.String("version", cfg.Version))
	}
	if len(baseAttrs) > 0 {
		handler = handler.WithAttrs(baseAttrs)
	}

	l := slog.New(handler)
	slog.SetDefault(l)
	// 标准库 log.Printf 会自动转发至 slog.Default()，去掉冗余时间戳前缀
	log.SetFlags(0)
	return cleanup, activeSink, nil
}

func newStreamHandler(cfg Config, w *os.File) slog.Handler {
	opts := &slog.HandlerOptions{
		Level:     cfg.Level,
		AddSource: cfg.AddSource,
	}
	var base slog.Handler
	if cfg.Format == FormatJSON {
		base = slog.NewJSONHandler(w, opts)
	} else {
		base = slog.NewTextHandler(w, opts)
	}
	return &contextAttrHandler{Handler: base}
}

// contextAttrHandler 在 stdout/stderr 模式下也自动注入 context 中的 request_id。
type contextAttrHandler struct {
	slog.Handler
}

func (h *contextAttrHandler) Handle(ctx context.Context, r slog.Record) error {
	if reqID := RequestIDFromContext(ctx); reqID != "" {
		r = r.Clone()
		r.AddAttrs(slog.String("request_id", reqID))
	}
	return h.Handler.Handle(ctx, r)
}

func (h *contextAttrHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &contextAttrHandler{Handler: h.Handler.WithAttrs(attrs)}
}

func (h *contextAttrHandler) WithGroup(name string) slog.Handler {
	return &contextAttrHandler{Handler: h.Handler.WithGroup(name)}
}

func isTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

// WithRequestID 将请求追踪 ID 注入 context。
func WithRequestID(ctx context.Context, reqID string) context.Context {
	if reqID == "" {
		return ctx
	}
	return context.WithValue(ctx, requestIDKey{}, reqID)
}

// RequestIDFromContext 从 context 获取请求追踪 ID。
func RequestIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(requestIDKey{}).(string); ok {
		return v
	}
	return ""
}

// MaskSecret 对敏感标识（如 openid、token、secret）做脱敏，保留少量前后缀便于排查。
func MaskSecret(s string) string {
	s = strings.TrimSpace(s)
	n := len(s)
	if n == 0 {
		return ""
	}
	if n <= 6 {
		return "***"
	}
	return s[:3] + "***" + s[n-3:]
}

// teeHandler 将日志同时分发至多个 handler（用于 journald + 交互终端双写）。
type teeHandler struct {
	handlers []slog.Handler
}

func (t *teeHandler) Enabled(ctx context.Context, level slog.Level) bool {
	for _, h := range t.handlers {
		if h.Enabled(ctx, level) {
			return true
		}
	}
	return false
}

func (t *teeHandler) Handle(ctx context.Context, r slog.Record) error {
	var firstErr error
	for _, h := range t.handlers {
		if h.Enabled(ctx, r.Level) {
			if err := h.Handle(ctx, r.Clone()); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func (t *teeHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	next := make([]slog.Handler, len(t.handlers))
	for i, h := range t.handlers {
		next[i] = h.WithAttrs(slices.Clone(attrs))
	}
	return &teeHandler{handlers: next}
}

func (t *teeHandler) WithGroup(name string) slog.Handler {
	next := make([]slog.Handler, len(t.handlers))
	for i, h := range t.handlers {
		next[i] = h.WithGroup(name)
	}
	return &teeHandler{handlers: next}
}
