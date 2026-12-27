//go:build !linux

package logger

import "errors"

var errJournaldUnsupported = errors.New("systemd journald is only supported on linux")

func openJournalWriter() (journalWriter, error) {
	return nil, errJournaldUnsupported
}
