package fsio

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAtomicReplaceCreatesParentAndSwapsContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "file.txt")
	if err := AtomicReplace(path, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := AtomicReplace(path, []byte("second")); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "second" {
		t.Fatalf("body = %q", body)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "file.txt" {
		t.Fatalf("leftover temp files: %v", entries)
	}
}

func TestAppendTextNormalizesCRLFAndPreservesExistingBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "append.txt")
	if err := os.WriteFile(path, []byte("existing\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := AppendText(path, "new\r\nline\r\n"); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "existing\r\nnew\nline\n" {
		t.Fatalf("body = %q", body)
	}
}
