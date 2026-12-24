package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

func initImpactGitRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(cfg, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+cfg)
	runCmd := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runCmd("init", "-b", "main")
	runCmd("config", "user.name", "Test")
	runCmd("config", "user.email", "test@example.invalid")
	return repo
}

func writeGitFile(t *testing.T, repo, rel, body string) {
	t.Helper()
	full := filepath.Join(repo, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDiffTreeStatusAndTreeBlobHashesUnicodeSpaces(t *testing.T) {
	repo := initImpactGitRepo(t)
	spaceFile := "dir name/hello world.go"
	utf8File := "目录/说明.txt"
	writeGitFile(t, repo, "a.go", "package a\n")
	writeGitFile(t, repo, spaceFile, "package d\n")
	writeGitFile(t, repo, utf8File, "v1\n")

	t1, ok := WorktreeTreeHash(repo)
	if !ok {
		t.Fatal("t1 failed")
	}
	hashes1, ok := TreeBlobHashes(repo, t1)
	if !ok {
		t.Fatal("TreeBlobHashes t1 failed")
	}
	if hashes1["a.go"] == "" || hashes1[spaceFile] == "" || hashes1[utf8File] == "" {
		t.Fatalf("missing expected blobs: %+v", hashes1)
	}

	// Modify utf8File, add new file, remove a.go.
	writeGitFile(t, repo, utf8File, "v2\n")
	writeGitFile(t, repo, "added file.go", "package added\n")
	if err := os.Remove(filepath.Join(repo, "a.go")); err != nil {
		t.Fatal(err)
	}
	t2, ok := WorktreeTreeHash(repo)
	if !ok {
		t.Fatal("t2 failed")
	}
	changes, ok := DiffTreeStatus(repo, t1, t2)
	if !ok {
		t.Fatal("DiffTreeStatus failed")
	}
	want := []TreeChange{
		{Status: "D", Path: "a.go"},
		{Status: "A", Path: "added file.go"},
		{Status: "M", Path: utf8File},
	}
	if !reflect.DeepEqual(changes, want) {
		t.Fatalf("changes:\n got: %+v\nwant: %+v", changes, want)
	}
	hashes2, ok := TreeBlobHashes(repo, t2)
	if !ok {
		t.Fatal("TreeBlobHashes t2 failed")
	}
	if hashes2[spaceFile] != hashes1[spaceFile] {
		t.Fatal("unchanged space file blob hash changed")
	}
	if hashes2[utf8File] == hashes1[utf8File] {
		t.Fatal("modified utf8 file blob hash did not change")
	}
	if _, exists := hashes2["a.go"]; exists {
		t.Fatal("deleted file should not appear in t2 blobs")
	}
	if _, ok := DiffTreeStatus(repo, "bad", t2); ok {
		t.Fatal("invalid tree hash must fail")
	}
	if _, ok := TreeBlobHashes(repo, "bad"); ok {
		t.Fatal("invalid tree hash must fail")
	}
}
