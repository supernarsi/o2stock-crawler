package db

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

const defaultSlowSQLThreshold = 200 * time.Millisecond

// slogGormLogger 将 GORM 日志接入统一 slog / journald 通道。
type slogGormLogger struct {
	debug         bool
	slowThreshold time.Duration
}

func newSlogGormLogger(debug bool) gormlogger.Interface {
	return &slogGormLogger{
		debug:         debug,
		slowThreshold: defaultSlowSQLThreshold,
	}
}

func (l *slogGormLogger) LogMode(level gormlogger.LogLevel) gormlogger.Interface {
	cp := *l
	cp.debug = level >= gormlogger.Info
	return &cp
}

// 不记录 GORM 的格式参数。数据库错误和插值后的 SQL 均可能含用户数据。
func (l *slogGormLogger) Info(ctx context.Context, _ string, _ ...any) {
	if l.debug {
		slog.DebugContext(ctx, "gorm info", slog.String("module", "gorm"))
	}
}

func (l *slogGormLogger) Warn(ctx context.Context, _ string, _ ...any) {
	slog.WarnContext(ctx, "gorm warning", slog.String("module", "gorm"))
}

func (l *slogGormLogger) Error(ctx context.Context, _ string, _ ...any) {
	slog.ErrorContext(ctx, "gorm error", slog.String("module", "gorm"))
}

// ParamsFilter 避免 GORM 为日志展开参数。
func (l *slogGormLogger) ParamsFilter(_ context.Context, sql string, _ ...any) (string, []any) {
	return sql, nil
}

func (l *slogGormLogger) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	elapsed := time.Since(begin)
	level, msg := slog.LevelDebug, "gorm query"
	switch {
	case err != nil && !errors.Is(err, gorm.ErrRecordNotFound):
		level, msg = slog.LevelError, "gorm query error"
	case l.slowThreshold > 0 && elapsed > l.slowThreshold:
		level, msg = slog.LevelWarn, "gorm slow query"
	case !l.debug:
		return
	}
	query, rows := fc()
	op := "other"
	if word, _, _ := strings.Cut(strings.TrimSpace(query), " "); len(word) <= 8 {
		switch strings.ToUpper(word) {
		case "SELECT", "INSERT", "UPDATE", "DELETE", "REPLACE", "CREATE", "ALTER", "DROP":
			op = strings.ToUpper(word)
		}
	}
	attrs := []slog.Attr{slog.String("module", "gorm"), slog.String("operation", op), slog.Int64("elapsed_ms", elapsed.Milliseconds()), slog.Int64("rows", rows)}
	if err != nil {
		attrs = append(attrs, slog.String("error_type", fmt.Sprintf("%T", err)))
		var driverErr *mysql.MySQLError
		if errors.As(err, &driverErr) {
			attrs = append(attrs, slog.Int("mysql_code", int(driverErr.Number)))
		}
	}
	slog.LogAttrs(ctx, level, msg, attrs...)
}
