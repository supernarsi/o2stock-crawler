package db

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestSQLLogRedaction(t *testing.T) {
	var b bytes.Buffer
	prev := slog.Default()
	defer slog.SetDefault(prev)
	slog.SetDefault(slog.New(slog.NewTextHandler(&b, &slog.HandlerOptions{Level: slog.LevelDebug})))
	query := func() (string, int64) { return "INSERT INTO user VALUES ('PRIVATE_SESSION','PRIVATE_OPENID')", 1 }
	for _, debug := range []bool{false, true} {
		b.Reset()
		l := newSlogGormLogger(debug)
		l.Trace(t.Context(), time.Now(), query, errors.New("duplicate PRIVATE_OPENID"))
		l.Trace(t.Context(), time.Now().Add(-time.Second), query, nil)
		l.Trace(t.Context(), time.Now(), query, nil)
		l.Error(t.Context(), "bad %s", "PRIVATE_OPENID")
		if strings.Contains(b.String(), "PRIVATE_") || !strings.Contains(b.String(), "operation=INSERT") || !strings.Contains(b.String(), "gorm slow query") || !strings.Contains(b.String(), "gorm query error") {
			t.Fatal(b.String())
		}
	}
}
