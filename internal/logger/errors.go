package logger

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"

	"github.com/go-sql-driver/mysql"
)

// HTTPError 不转发包含完整 URL 的网络错误，保留取消和超时语义。
func HTTPError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	var u *url.Error
	if errors.As(err, &u) {
		if u.Timeout() {
			return context.DeadlineExceeded
		}
		err = u.Err
	}
	return fmt.Errorf("HTTP request failed (%T)", err)
}

// sanitizeAttr 覆盖上层业务对底层错误再次包装并记录的路径。
func sanitizeAttr(_ []string, a slog.Attr) slog.Attr {
	if a.Value.Kind() != slog.KindAny {
		return a
	}
	err, ok := a.Value.Any().(error)
	if !ok {
		return a
	}
	var sqlErr *mysql.MySQLError
	var urlErr *url.Error
	switch {
	case errors.As(err, &sqlErr) && sqlErr != nil:
		return slog.String(a.Key, fmt.Sprintf("MySQL error %d", sqlErr.Number))
	case errors.As(err, &urlErr):
		return slog.String(a.Key, HTTPError(err).Error())
	}
	return a
}
