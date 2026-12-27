//go:build linux

package logger

import (
	"errors"
	"net"
	"os"
	"sync"
	"time"
)

const defaultJournalSocketPath = "/run/systemd/journal/socket"

type unixgramJournalWriter struct {
	mu   sync.Mutex
	conn *net.UnixConn
}

func openJournalWriter() (journalWriter, error) {
	if _, err := os.Stat(defaultJournalSocketPath); err != nil {
		return nil, err
	}
	raddr, err := net.ResolveUnixAddr("unixgram", defaultJournalSocketPath)
	if err != nil {
		return nil, err
	}
	conn, err := net.DialUnix("unixgram", nil, raddr)
	if err != nil {
		return nil, err
	}
	return &unixgramJournalWriter{conn: conn}, nil
}

func (w *unixgramJournalWriter) WriteEntry(payload []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.conn == nil {
		return errors.New("journald connection closed")
	}
	if err := w.conn.SetWriteDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		return err
	}
	_, err := w.conn.Write(payload)
	return err
}

func (w *unixgramJournalWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.conn == nil {
		return nil
	}
	err := w.conn.Close()
	w.conn = nil
	return err
}
