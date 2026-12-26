package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

func runCtxGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestResolveRepoContext(t *testing.T) {
	repo := t.TempDir()
	runCtxGit(t, repo, "init", "-b", "main")
	runCtxGit(t, repo, "config", "user.name", "Test")
	runCtxGit(t, repo, "config", "user.email", "test@example.com")
	sub := filepath.Join(repo, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCtxGit(t, repo, "add", ".")
	runCtxGit(t, repo, "commit", "-m", "init")

	wantRoot := ResolveAbs(repo)
	wantGitDir := ResolveAbs(filepath.Join(repo, ".git"))
	for _, target := range []string{repo, sub} {
		ctx := ResolveRepoContext(target)
		if !ctx.InRepo || !ctx.InWorkTree || ctx.Root != wantRoot || ctx.GitDir != wantGitDir {
			t.Fatalf("ResolveRepoContext(%q) = %+v, want root=%q gitDir=%q inRepo=true inWorkTree=true", target, ctx, wantRoot, wantGitDir)
		}
	}

	// Linked worktree resolves distinct GitDir and Root.
	linked := filepath.Join(t.TempDir(), "wt")
	runCtxGit(t, repo, "worktree", "add", "-b", "wt-branch", linked)
	wtCtx := ResolveRepoContext(linked)
	if !wtCtx.InRepo || !wtCtx.InWorkTree || wtCtx.Root != ResolveAbs(linked) || wtCtx.GitDir == wantGitDir {
		t.Fatalf("linked worktree ctx = %+v (main gitDir=%q)", wtCtx, wantGitDir)
	}

	// Non-repo directory falls back to cleaned path with InRepo=false.
	nonRepo := t.TempDir()
	nonCtx := ResolveRepoContext(nonRepo)
	if nonCtx.InRepo || nonCtx.InWorkTree || nonCtx.GitDir != "" || nonCtx.Root != ResolveAbs(nonRepo) {
		t.Fatalf("non-repo ctx = %+v, want root=%q inRepo=false", nonCtx, ResolveAbs(nonRepo))
	}
}

func TestAddedLinesWithEntriesAndWorktreeTreeHashForRootParity(t *testing.T) {
	repo := t.TempDir()
	runCtxGit(t, repo, "init", "-b", "main")
	runCtxGit(t, repo, "config", "user.name", "Test")
	runCtxGit(t, repo, "config", "user.email", "test@example.com")
	tracked := filepath.Join(repo, "a.txt")
	if err := os.WriteFile(tracked, []byte("line1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCtxGit(t, repo, "add", ".")
	runCtxGit(t, repo, "commit", "-m", "init")

	if err := os.WriteFile(tracked, []byte("line1\nline2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "u.txt"), []byte("untracked\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	entries, ok := StatusEntries(repo)
	if !ok {
		t.Fatal("StatusEntries failed")
	}
	gotLines := AddedLinesWithEntries(repo, "HEAD", entries)
	wantLines := AddedLines(repo, "HEAD")
	if !reflect.DeepEqual(gotLines, wantLines) {
		t.Fatalf("AddedLinesWithEntries = %+v, want %+v", gotLines, wantLines)
	}

	root, ok := Toplevel(repo)
	if !ok {
		t.Fatal("Toplevel failed")
	}
	h1, ok1 := WorktreeTreeHash(repo)
	h2, ok2 := WorktreeTreeHashForRoot(root)
	if !ok1 || !ok2 || h1 != h2 {
		t.Fatalf("WorktreeTreeHash=%q(%v) vs WorktreeTreeHashForRoot=%q(%v)", h1, ok1, h2, ok2)
	}
}
