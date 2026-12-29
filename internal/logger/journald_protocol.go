package logger

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// maxJournalDatagramBytes 保守限制单条 unixgram 报文体积，避免触发 EMSGSIZE。
	maxJournalDatagramBytes = 60 * 1024
	maxJournalMessageBytes  = 32 * 1024
)

// journalWriter 抽象底层写入，便于 Linux unixgram 实现与跨平台单测。
type journalWriter interface {
	WriteEntry(payload []byte) error
	Close() error
}

type handlerOp struct {
	group string
	attrs []slog.Attr
}

// journaldHandler 将 slog.Record 编码为 systemd Journal Native Protocol 发送。
// MESSAGE 字段输出标准单行 JSON（与 journalctl -o cat | jq 完美兼容），
// 同时保留原生 PRIORITY 与结构化 journald 字段以支持 -p 级别和 FIELD=VALUE 过滤。
type journaldHandler struct {
	writer    journalWriter
	app       string
	version   string
	level     slog.Level
	addSource bool
	preFields []journalField
	preOps    []handlerOp
	groups    []string
	fallback  io.Writer
}

func newJournaldHandler(w journalWriter, cfg Config) *journaldHandler {
	return &journaldHandler{
		writer:    w,
		app:       cfg.App,
		version:   cfg.Version,
		level:     cfg.Level,
		addSource: cfg.AddSource,
		fallback:  os.Stderr,
	}
}

func (h *journaldHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.level
}

func (h *journaldHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	clone := *h
	clone.preFields = make([]journalField, len(h.preFields), len(h.preFields)+len(attrs))
	copy(clone.preFields, h.preFields)
	for _, a := range attrs {
		appendJournalAttr(&clone.preFields, h.groups, a)
	}
	clone.preOps = append(slices.Clone(h.preOps), handlerOp{attrs: slices.Clone(attrs)})
	return &clone
}

func (h *journaldHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	clone := *h
	clone.groups = make([]string, 0, len(h.groups)+1)
	clone.groups = append(clone.groups, h.groups...)
	clone.groups = append(clone.groups, name)
	clone.preOps = append(slices.Clone(h.preOps), handlerOp{group: name})
	return &clone
}

func (h *journaldHandler) Handle(ctx context.Context, r slog.Record) error {
	fields := h.collectFields(ctx, r)
	payload := encodeJournalFields(fields, maxJournalDatagramBytes)
	if err := h.writer.WriteEntry(payload); err != nil {
		// journald 写入失败时降级到 stderr，绝不影响业务流程
		if h.fallback != nil {
			_, _ = fmt.Fprintf(h.fallback, "[journald-fallback] level=%s msg=%q err=%v\n", r.Level.String(), r.Message, err)
		}
		return nil
	}
	return nil
}

type journalField struct {
	key   string
	value string
}

func (h *journaldHandler) collectFields(ctx context.Context, r slog.Record) []journalField {
	attrFields := make([]journalField, 0, len(h.preFields)+r.NumAttrs())
	attrFields = append(attrFields, h.preFields...)
	r.Attrs(func(a slog.Attr) bool {
		appendJournalAttr(&attrFields, h.groups, a)
		return true
	})

	reqID := RequestIDFromContext(ctx)
	fields := make([]journalField, 0, 12+len(attrFields))
	fields = append(fields,
		journalField{key: "MESSAGE", value: h.formatJSONMessage(ctx, r, reqID)},
		journalField{key: "PRIORITY", value: strconv.Itoa(slogLevelToSyslogPriority(r.Level))},
	)
	if h.app != "" {
		fields = append(fields, journalField{key: "SYSLOG_IDENTIFIER", value: h.app})
	}
	if h.version != "" {
		fields = append(fields, journalField{key: "APP_VERSION", value: h.version})
	}
	if reqID != "" {
		fields = append(fields, journalField{key: "REQUEST_ID", value: reqID})
	}
	if (h.addSource || r.Level >= slog.LevelError) && r.PC != 0 {
		fs := runtime.CallersFrames([]uintptr{r.PC})
		f, _ := fs.Next()
		if f.File != "" {
			fields = append(fields,
				journalField{key: "CODE_FILE", value: f.File},
				journalField{key: "CODE_LINE", value: strconv.Itoa(f.Line)},
			)
			if f.Function != "" {
				fields = append(fields, journalField{key: "CODE_FUNC", value: f.Function})
			}
		}
	}

	fields = append(fields, attrFields...)
	return fields
}

// formatJSONMessage 使用标准 slog.JSONHandler 生成单行 JSON 作为 journald MESSAGE，
// 使 journalctl -t <app> -f 直接可读且可直接配合 journalctl -o cat | jq 排障。
func (h *journaldHandler) formatJSONMessage(ctx context.Context, r slog.Record, reqID string) string {
	var buf bytes.Buffer
	var jh slog.Handler = slog.NewJSONHandler(&buf, &slog.HandlerOptions{
		Level:       slog.LevelDebug,
		AddSource:   h.addSource,
		ReplaceAttr: sanitizeAttr,
	})
	if reqID != "" && !recordHasKey(r, "request_id") && !opsHasTopLevelKey(h.preOps, "request_id") {
		jh = jh.WithAttrs([]slog.Attr{slog.String("request_id", reqID)})
	}
	for _, op := range h.preOps {
		if op.group != "" {
			jh = jh.WithGroup(op.group)
		} else if len(op.attrs) > 0 {
			jh = jh.WithAttrs(op.attrs)
		}
	}
	if err := jh.Handle(ctx, r.Clone()); err != nil {
		return r.Message
	}
	return string(bytes.TrimRight(buf.Bytes(), "\r\n"))
}

func opsHasTopLevelKey(ops []handlerOp, key string) bool {
	inGroup := false
	for _, op := range ops {
		if op.group != "" {
			inGroup = true
			continue
		}
		if inGroup {
			continue
		}
		for _, a := range op.attrs {
			if a.Key == key {
				return true
			}
		}
	}
	return false
}

func recordHasKey(r slog.Record, key string) bool {
	found := false
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == key {
			found = true
			return false
		}
		return true
	})
	return found
}

func appendJournalAttr(fields *[]journalField, groups []string, a slog.Attr) {
	a.Value = a.Value.Resolve()
	a = sanitizeAttr(groups, a)
	if a.Equal(slog.Attr{}) {
		return
	}
	if a.Value.Kind() == slog.KindGroup {
		subGroups := groups
		if a.Key != "" {
			subGroups = append(slices.Clone(groups), a.Key)
		}
		for _, sub := range a.Value.Group() {
			appendJournalAttr(fields, subGroups, sub)
		}
		return
	}

	rawKey := a.Key
	if len(groups) > 0 {
		rawKey = strings.Join(groups, "_") + "_" + a.Key
	}
	key := sanitizeJournalKey(rawKey)
	if key == "" {
		return
	}
	*fields = append(*fields, journalField{
		key:   key,
		value: formatAttrValue(a.Value),
	})
}

func formatAttrValue(v slog.Value) string {
	switch v.Kind() {
	case slog.KindString:
		return v.String()
	case slog.KindInt64:
		return strconv.FormatInt(v.Int64(), 10)
	case slog.KindUint64:
		return strconv.FormatUint(v.Uint64(), 10)
	case slog.KindFloat64:
		return strconv.FormatFloat(v.Float64(), 'f', -1, 64)
	case slog.KindBool:
		return strconv.FormatBool(v.Bool())
	case slog.KindDuration:
		return v.Duration().String()
	case slog.KindTime:
		return v.Time().Format("2006-01-02T15:04:05.000Z07:00")
	default:
		return fmt.Sprint(v.Any())
	}
}

// sanitizeJournalKey 将任意属性名规范为 journald 合法字段名（仅含 [A-Z0-9_]，且不以下划线开头）。
func sanitizeJournalKey(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(raw) + 4)
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case c >= 'a' && c <= 'z':
			b.WriteByte(c - ('a' - 'A'))
		case (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_':
			b.WriteByte(c)
		default:
			b.WriteByte('_')
		}
	}
	key := b.String()
	// journald 忽略调用方传入的 "_" 开头字段（系统保留字段）
	if strings.HasPrefix(key, "_") {
		key = "APP" + key
	}
	// journald 要求字段名不能以数字开头
	if key[0] >= '0' && key[0] <= '9' {
		key = "F_" + key
	}
	// 避免覆盖协议核心字段
	switch key {
	case "MESSAGE", "PRIORITY", "SYSLOG_IDENTIFIER":
		return "ATTR_" + key
	}
	return key
}

// slogLevelToSyslogPriority 将 slog 级别映射为 syslog/journald PRIORITY (0-7)。
func slogLevelToSyslogPriority(level slog.Level) int {
	switch {
	case level >= slog.LevelError:
		return 3 // LOG_ERR
	case level >= slog.LevelWarn:
		return 4 // LOG_WARNING
	case level >= slog.LevelInfo:
		return 6 // LOG_INFO
	default:
		return 7 // LOG_DEBUG
	}
}

// encodeJournalFields 将字段列表编码为 systemd Journal Native Protocol 报文。
// 若报文超出 maxBytes，会自动截断过长字段并附加 TRUNCATED=1。
func encodeJournalFields(fields []journalField, maxBytes int) []byte {
	var buf bytes.Buffer
	truncated := false

	for _, f := range fields {
		val := f.value
		if f.key == "MESSAGE" && len(val) > maxJournalMessageBytes {
			val = truncateUTF8(val, maxJournalMessageBytes) + "...[truncated]"
			truncated = true
		}

		entry := encodeSingleField(f.key, val)
		if maxBytes > 0 && buf.Len()+len(entry) > maxBytes-32 {
			// 如果是第一条 MESSAGE 仍然超限，按剩余空间裁剪
			if f.key == "MESSAGE" && maxBytes > 64 {
				allowed := maxBytes - 64
				if len(val) > allowed {
					val = truncateUTF8(val, allowed)
				}
				entry = encodeSingleField(f.key, val)
				buf.Write(entry)
			}
			truncated = true
			continue
		}
		buf.Write(entry)
	}

	if truncated {
		buf.WriteString("TRUNCATED=1\n")
	}
	return buf.Bytes()
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes || maxBytes <= 0 {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func encodeSingleField(key, val string) []byte {
	var b bytes.Buffer
	if needsBinaryEncoding(val) {
		b.WriteString(key)
		b.WriteByte('\n')
		var lenBuf [8]byte
		binary.LittleEndian.PutUint64(lenBuf[:], uint64(len(val)))
		b.Write(lenBuf[:])
		b.WriteString(val)
		b.WriteByte('\n')
		return b.Bytes()
	}
	b.WriteString(key)
	b.WriteByte('=')
	b.WriteString(val)
	b.WriteByte('\n')
	return b.Bytes()
}

func needsBinaryEncoding(val string) bool {
	if len(val) == 0 {
		return false
	}
	if val[0] == ' ' || val[len(val)-1] == ' ' {
		return true
	}
	for i := 0; i < len(val); i++ {
		if val[i] == '\n' || val[i] == 0 {
			return true
		}
	}
	return false
}
