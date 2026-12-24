// Package fsio owns atomic file replacement and append helpers shared by state
// persistence, install and handoff. It performs no policy decisions.
package fsio

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// AtomicReplace writes data to a unique sibling temp file, flushes it, then
// swaps it into path with a short retry loop for transient Windows file locks.
func AtomicReplace(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	base := filepath.Base(path)
	temp, err := os.CreateTemp(dir, "."+base+".*.tmp")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	cleanup := func() {
		_ = os.Remove(tempPath)
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		cleanup()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		cleanup()
		return err
	}
	if err := temp.Close(); err != nil {
		cleanup()
		return err
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if lastErr = os.Rename(tempPath, path); lastErr == nil {
			return nil
		}
		time.Sleep(time.Duration(attempt+1) * 150 * time.Millisecond)
	}
	cleanup()
	return lastErr
}

// AppendText appends LF-normalized text atomically, preserving existing bytes.
func AppendText(path, text string) error {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	var existing []byte
	if body, err := os.ReadFile(path); err == nil {
		existing = body
	} else if !os.IsNotExist(err) {
		return err
	}
	combined := make([]byte, 0, len(existing)+len(normalized))
	combined = append(combined, existing...)
	combined = append(combined, []byte(normalized)...)
	return AtomicReplace(path, combined)
}
