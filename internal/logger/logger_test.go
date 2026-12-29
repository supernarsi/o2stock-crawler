package logger

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
)

type memoryJournalWriter struct {
	entries [][]byte
}

func (m *memoryJournalWriter) WriteEntry(payload []byte) error {
	cp := make([]byte, len(payload))
	copy(cp, payload)
	m.entries = append(m.entries, cp)
	return nil
}

func (m *memoryJournalWriter) Close() error { return nil }

func TestJournaldHandler_EncodingAndFields(t *testing.T) {
	mw := &memoryJournalWriter{}
	h := newJournaldHandler(mw, Config{
		App:     "o2stock-api",
		Version: "1.2.1",
		Level:   slog.LevelDebug,
	})
	l := slog.New(h.WithAttrs([]slog.Attr{slog.String("module", "auth")}).WithGroup("http"))

	ctx := WithRequestID(context.Background(), "req-12345")
	l.WarnContext(ctx, "request slow",
		slog.String("method", "GET"),
		slog.Int("status", 200),
		slog.String("_reserved", "safe"),
		slog.String("detail", "line1\nline2"),
	)

	if len(mw.entries) != 1 {
		t.Fatalf("expected 1 journal entry, got %d", len(mw.entries))
	}
	raw := mw.entries[0]
	text := string(raw)

	mustContain := []string{
		"PRIORITY=4\n",
		"SYSLOG_IDENTIFIER=o2stock-api\n",
		"APP_VERSION=1.2.1\n",
		"REQUEST_ID=req-12345\n",
		"MODULE=auth\n",
		"HTTP_METHOD=GET\n",
		"HTTP_STATUS=200\n",
		"HTTP__RESERVED=safe\n",
	}
	for _, want := range mustContain {
		if !strings.Contains(text, want) {
			t.Errorf("expected journal payload to contain %q, got:\n%s", want, text)
		}
	}

	// 验证 MESSAGE 为单行合法 JSON，包含 level/msg/request_id 及结构化字段
	msgLine, _, found := strings.Cut(text, "\n")
	if !found || !strings.HasPrefix(msgLine, "MESSAGE=") {
		t.Fatalf("expected first line to be MESSAGE=..., got:\n%s", text)
	}
	var msgJSON map[string]any
	if err := json.Unmarshal([]byte(strings.TrimPrefix(msgLine, "MESSAGE=")), &msgJSON); err != nil {
		t.Fatalf("expected MESSAGE to be valid JSON, err=%v, raw=%s", err, msgLine)
	}
	if msgJSON["level"] != "WARN" || msgJSON["msg"] != "request slow" || msgJSON["request_id"] != "req-12345" || msgJSON["module"] != "auth" {
		t.Fatalf("unexpected MESSAGE JSON fields: %+v", msgJSON)
	}
	httpGroup, ok := msgJSON["http"].(map[string]any)
	if !ok || httpGroup["method"] != "GET" || httpGroup["status"] != float64(200) {
		t.Fatalf("expected http group in MESSAGE JSON, got: %+v", msgJSON)
	}

	// 验证多行字段使用 systemd 二进制长度编码：HTTP_DETAIL\n<uint64-le><bytes>\n
	var expectedBin bytes.Buffer
	expectedBin.WriteString("HTTP_DETAIL\n")
	var lenBuf [8]byte
	binary.LittleEndian.PutUint64(lenBuf[:], uint64(len("line1\nline2")))
	expectedBin.Write(lenBuf[:])
	expectedBin.WriteString("line1\nline2\n")
	if !bytes.Contains(raw, expectedBin.Bytes()) {
		t.Errorf("expected binary encoded multiline field in payload")
	}
}

func TestSanitizeJournalKey(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"request_id", "REQUEST_ID"},
		{"http.status-code", "HTTP_STATUS_CODE"},
		{"_systemd_unit", "APP_SYSTEMD_UNIT"},
		{"123abc", "F_123ABC"},
		{"message", "ATTR_MESSAGE"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := sanitizeJournalKey(tc.in); got != tc.want {
			t.Errorf("sanitizeJournalKey(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestEncodeJournalFields_Truncation(t *testing.T) {
	longMsg := strings.Repeat("a", 500)
	payload := encodeJournalFields([]journalField{
		{key: "MESSAGE", value: longMsg},
		{key: "EXTRA", value: strings.Repeat("b", 500)},
	}, 200)

	if !bytes.Contains(payload, []byte("TRUNCATED=1\n")) {
		t.Fatalf("expected TRUNCATED=1 in oversize payload, got len=%d", len(payload))
	}
}

func TestMaskSecret(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"abc", "***"},
		{"123456", "***"},
		{"oAbC123456xy9", "oAb***xy9"},
	}
	for _, tc := range cases {
		if got := MaskSecret(tc.in); got != tc.want {
			t.Errorf("MaskSecret(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestJournaldHandler_WithGroupBeforeWithAttrs(t *testing.T) {
	mw := &memoryJournalWriter{}
	h := newJournaldHandler(mw, Config{App: "o2stock-api", Level: slog.LevelDebug})
	l := slog.New(h.WithGroup("http").WithAttrs([]slog.Attr{slog.String("method", "POST")}))
	l.Info("grouped attr")

	if len(mw.entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(mw.entries))
	}
	if !strings.Contains(string(mw.entries[0]), "HTTP_METHOD=POST\n") {
		t.Fatalf("expected HTTP_METHOD=POST in payload, got:\n%s", string(mw.entries[0]))
	}
}

func TestTruncateUTF8_PreservesValidRuneBoundary(t *testing.T) {
	s := "中文测试字符串"
	got := truncateUTF8(s, 7) // 每个中文 3 字节，7 字节应退回到 6 字节（"中文"）
	if got != "中文" {
		t.Fatalf("truncateUTF8(%q, 7) = %q, want %q", s, got, "中文")
	}
}

func TestContextAttrHandler_InjectsRequestID(t *testing.T) {
	var buf bytes.Buffer
	h := &contextAttrHandler{Handler: slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})}
	l := slog.New(h)
	ctx := WithRequestID(context.Background(), "req-abc")
	l.InfoContext(ctx, "hello")
	if !strings.Contains(buf.String(), "request_id=req-abc") {
		t.Fatalf("expected request_id in stdout log, got: %s", buf.String())
	}
}

func TestWrappedErrorRedaction(t *testing.T) {
	var buf bytes.Buffer
	stream := slog.NewJSONHandler(&buf, &slog.HandlerOptions{ReplaceAttr: sanitizeAttr})
	mw := &memoryJournalWriter{}
	for _, handler := range []slog.Handler{stream, newJournaldHandler(mw, Config{})} {
		l := slog.New(handler)
		l.Error("query", slog.Any("err", fmt.Errorf("create: %w", &mysql.MySQLError{Number: 1062, Message: "PRIVATE_OPENID"})))
		l.Error("network", slog.Any("err", &url.Error{URL: "https://example.invalid/?secret=PRIVATE_SECRET", Err: errors.New("PRIVATE_TOKEN")}))
	}
	for _, out := range []string{buf.String(), string(bytes.Join(mw.entries, nil))} {
		if strings.Contains(out, "PRIVATE_") || !strings.Contains(out, "1062") || !strings.Contains(out, "HTTP request failed") {
			t.Fatal(out)
		}
	}
}
