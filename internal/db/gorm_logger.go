package db

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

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

func (l *slogGormLogger) Info(ctx context.Context, msg string, data ...any) {
	if !l.debug {
		return
	}
	slog.DebugContext(ctx, fmt.Sprintf(msg, data...), slog.String("module", "gorm"))
}

func (l *slogGormLogger) Warn(ctx context.Context, msg string, data ...any) {
	slog.WarnContext(ctx, fmt.Sprintf(msg, data...), slog.String("module", "gorm"))
}

func (l *slogGormLogger) Error(ctx context.Context, msg string, data ...any) {
	slog.ErrorContext(ctx, fmt.Sprintf(msg, data...), slog.String("module", "gorm"))
}

func (l *slogGormLogger) Trace(ctx context.Context, begin time.Time, fc func() (sql string, rowsAffected int64), err error) {
	elapsed := time.Since(begin)
	elapsedMs := elapsed.Milliseconds()

	switch {
	case err != nil && !errors.Is(err, gorm.ErrRecordNotFound):
		sqlStr, rows := fc()
		slog.ErrorContext(ctx, "gorm query error",
			slog.String("module", "gorm"),
			slog.Int64("elapsed_ms", elapsedMs),
			slog.Int64("rows", rows),
			slog.String("sql", sqlStr),
			slog.Any("err", err),
		)
	case l.slowThreshold > 0 && elapsed > l.slowThreshold:
		sqlStr, rows := fc()
		slog.WarnContext(ctx, "gorm slow query",
			slog.String("module", "gorm"),
			slog.Int64("elapsed_ms", elapsedMs),
			slog.Int64("rows", rows),
			slog.String("sql", sqlStr),
		)
	case l.debug:
		sqlStr, rows := fc()
		slog.DebugContext(ctx, "gorm query",
			slog.String("module", "gorm"),
			slog.Int64("elapsed_ms", elapsedMs),
			slog.Int64("rows", rows),
			slog.String("sql", sqlStr),
		)
	}
}
