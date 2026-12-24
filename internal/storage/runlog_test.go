package storage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSaveRunLogSmallAndTruncatedUTF8(t *testing.T) {
	dir := t.TempDir()
	path := RunLogPath(dir)

	truncated, err := SaveRunLog(path, "line1\r\nline2")
	if err != nil || truncated {
		t.Fatalf("small save err=%v truncated=%v", err, truncated)
	}
	body, err := os.ReadFile(path)
	if err != nil || string(body) != "line1\nline2\n" {
		t.Fatalf("small body=%q err=%v", body, err)
	}

	large := "HEAD-START\n" + strings.Repeat("长行输出", 120000) + "\nTAIL-END\n"
	if len(large) <= MaxRunLogBytes {
		t.Fatalf("fixture too small: %d", len(large))
	}
	truncated, err = SaveRunLog(path, large)
	if err != nil || !truncated {
		t.Fatalf("large save err=%v truncated=%v", err, truncated)
	}
	body, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) > MaxRunLogBytes || !utf8.Valid(body) {
		t.Fatalf("truncated log invalid: len=%d valid=%v", len(body), utf8.Valid(body))
	}
	text := string(body)
	if !strings.HasPrefix(text, "HEAD-START\n") || !strings.HasSuffix(text, "TAIL-END\n") || !strings.Contains(text, "byte(s) omitted") {
		t.Fatalf("head/tail/marker missing in truncated log")
	}
}

func TestSaveRunLogFailureLeavesNoTempFiles(t *testing.T) {
	dir := t.TempDir()
	target := RunLogPath(dir)
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "keep.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveRunLog(target, "data\n"); err == nil {
		t.Fatal("expected error saving onto non-empty directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != RunLogFileName {
		t.Fatalf("leftover temp files: %v", entries)
	}
}
