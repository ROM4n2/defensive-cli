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

func TestAtomicReplaceCleansTempAndPreservesTargetOnFailure(t *testing.T) {
	dir := t.TempDir()
	// Use a non-empty directory as the destination path so os.Rename fails
	// on both Windows and POSIX while leaving the destination intact.
	target := filepath.Join(dir, "state.json")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(target, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := AtomicReplace(target, []byte("replacement\n")); err == nil {
		t.Fatal("AtomicReplace onto non-empty directory succeeded, want error")
	}

	body, err := os.ReadFile(sentinel)
	if err != nil {
		t.Fatalf("destination sentinel lost: %v", err)
	}
	if string(body) != "original\n" {
		t.Fatalf("sentinel body = %q, want original", body)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "state.json" {
		t.Fatalf("leftover temp files in %s: %v", dir, entries)
	}
}
