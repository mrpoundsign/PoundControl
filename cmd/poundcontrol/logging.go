package main

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
)

const maxLogFileBytes = 5 * 1024 * 1024 // 5 MiB rotation cap

// bestEffortLogWriter writes to the primary log file and mirrors to stderr without
// letting Windows GUI invalid-stderr-handle errors abort file writes.
type bestEffortLogWriter struct {
	mu     sync.Mutex
	file   *os.File
	stderr io.Writer
}

func (w *bestEffortLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.stderr != nil {
		_, _ = w.stderr.Write(p)
	}
	if w.file != nil {
		return w.file.Write(p)
	}
	return len(p), nil
}

// setupAppLogging mirrors standard Go log output (including plugin logs) to logPath
// with a simple single-backup 5 MiB size rotation, returning a cleanup hook.
func setupAppLogging(logPath string) func() {
	if logPath == "" {
		return func() {}
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return func() {}
	}
	if info, err := os.Stat(logPath); err == nil && info.Size() >= maxLogFileBytes {
		backupPath := logPath + ".1"
		_ = os.Remove(backupPath)
		_ = os.Rename(logPath, backupPath)
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return func() {}
	}

	prevOut := log.Writer()
	prevFlags := log.Flags()
	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds)
	log.SetOutput(&bestEffortLogWriter{
		file:   f,
		stderr: os.Stderr,
	})

	return func() {
		log.SetOutput(prevOut)
		log.SetFlags(prevFlags)
		_ = f.Close()
	}
}
