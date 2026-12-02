package main

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetupAppLoggingCreatesAndRotatesLogFile(t *testing.T) {
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "logs", "poundcontrol.log")

	cleanup := setupAppLogging(logPath)
	log.Printf("first line entry")
	cleanup()

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile(%s) error = %v", logPath, err)
	}
	if !strings.Contains(string(raw), "first line entry") {
		t.Fatalf("expected logged message in %s, got %q", logPath, string(raw))
	}

	// Pre-populate over maxLogFileBytes to verify rotation into .1.
	oversized := make([]byte, maxLogFileBytes+32)
	for i := range oversized {
		oversized[i] = 'a'
	}
	if err := os.WriteFile(logPath, oversized, 0o600); err != nil {
		t.Fatalf("WriteFile oversized error = %v", err)
	}

	cleanup2 := setupAppLogging(logPath)
	log.Printf("post-rotation entry")
	cleanup2()

	backupInfo, err := os.Stat(logPath + ".1")
	if err != nil {
		t.Fatalf("expected rotated backup log.1, stat err = %v", err)
	}
	if backupInfo.Size() < maxLogFileBytes {
		t.Fatalf("expected backup size >= %d, got %d", maxLogFileBytes, backupInfo.Size())
	}

	raw2, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile after rotation error = %v", err)
	}
	if !strings.Contains(string(raw2), "post-rotation entry") || strings.Contains(string(raw2), "aaaa") {
		t.Fatalf("expected fresh log with post-rotation entry only, got len=%d", len(raw2))
	}
}
