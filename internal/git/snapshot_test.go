package git

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestWorktreeSnapshotSessionReuseMatchesAndLeavesIndexUntouched(t *testing.T) {
	repo := thRepo(t)
	thWrite(t, repo, "cign.txt", "A\n")
	thCommitAll(t, repo, "add cign")
	thAddExclude(t, repo, "/cign.txt")
	thWrite(t, repo, "cign.txt", "B\n")
	thWrite(t, repo, "untracked.txt", "U\n")

	want, ok := WorktreeTreeHash(repo)
	if !ok {
		t.Fatal("WorktreeTreeHash failed")
	}
	before := thIndexFingerprint(t, repo)

	ctx := ResolveRepoContext(repo)
	session := NewWorktreeSnapshotSessionWithGitDir(ctx.Root, ctx.GitDir)
	defer session.Close()

	h1, ok1 := session.TreeHash()
	if !ok1 || h1 != want {
		t.Fatalf("1st TreeHash = %q(%v), want %q", h1, ok1, want)
	}
	tmpDir := session.tmpDir
	if tmpDir == "" || !session.reusable {
		t.Fatalf("expected reusable session with tmpDir, got tmpDir=%q reusable=%v", tmpDir, session.reusable)
	}
	h2, ok2 := session.TreeHash()
	if !ok2 || h2 != want {
		t.Fatalf("2nd TreeHash = %q(%v), want %q", h2, ok2, want)
	}
	if session.tmpDir != tmpDir || !session.reusable {
		t.Fatal("2nd unchanged TreeHash should reuse throwaway index")
	}
	if after := thIndexFingerprint(t, repo); after != before {
		t.Fatalf("real index mutated: %s -> %s", before, after)
	}

	session.Close()
	if _, err := os.Stat(tmpDir); !os.IsNotExist(err) {
		t.Fatalf("Close() did not remove tmpDir %q: err=%v", tmpDir, err)
	}
	session.Close() // idempotent
	var nilSession *WorktreeSnapshotSession
	nilSession.Close()
	if h, ok := nilSession.TreeHash(); ok || h != "" {
		t.Fatalf("nil session TreeHash = %q(%v), want empty false", h, ok)
	}
}

func TestWorktreeSnapshotSessionDetectsConcurrentEdit(t *testing.T) {
	repo := thRepo(t)
	session := NewWorktreeSnapshotSession(repo)
	defer session.Close()

	h1, ok1 := session.TreeHash()
	if !ok1 {
		t.Fatal("1st TreeHash failed")
	}
	thWrite(t, repo, "base.txt", "concurrent-edit\n")
	h2, ok2 := session.TreeHash()
	want2, wantOK := WorktreeTreeHash(repo)
	if !ok2 || !wantOK || h2 == h1 || h2 != want2 {
		t.Fatalf("concurrent edit mismatch: h1=%s h2=%s(%v) want=%s(%v)", h1, h2, ok2, want2, wantOK)
	}
	if session.reusable {
		t.Fatal("session must invalidate after observing a tree change")
	}
	// Reverting back should match original via full rebuild.
	thWrite(t, repo, "base.txt", "base-A\n")
	h3, ok3 := session.TreeHash()
	if !ok3 || h3 != h1 {
		t.Fatalf("3rd TreeHash after revert = %s(%v), want %s", h3, ok3, h1)
	}
}

func TestWorktreeSnapshotSessionDetectsTrackedIgnoredDeletionAndRecreation(t *testing.T) {
	repo := thRepo(t)
	thWrite(t, repo, "cign.txt", "tracked-v1\n")
	thCommitAll(t, repo, "add cign")
	thAddExclude(t, repo, "/cign.txt")
	thWrite(t, repo, "cign.txt", "tracked-v2\n")

	session := NewWorktreeSnapshotSession(repo)
	defer session.Close()

	h1, ok := session.TreeHash()
	if !ok || !thTreeHasBlob(t, repo, h1, "cign.txt") {
		t.Fatalf("1st snapshot missing tracked ignored blob: %s(%v)", h1, ok)
	}
	if err := os.Remove(filepath.Join(repo, "cign.txt")); err != nil {
		t.Fatal(err)
	}
	h2, ok := session.TreeHash()
	want2, okWant2 := WorktreeTreeHash(repo)
	if !ok || !okWant2 || h2 == h1 || h2 != want2 {
		t.Fatalf("tracked ignored deletion mismatch: h1=%s h2=%s(%v) want=%s(%v)", h1, h2, ok, want2, okWant2)
	}
	// Recreating the file must rebuild from the real index and include it again.
	thWrite(t, repo, "cign.txt", "tracked-v2\n")
	h3, ok := session.TreeHash()
	if !ok || h3 != h1 || !thTreeHasBlob(t, repo, h3, "cign.txt") {
		t.Fatalf("recreated tracked ignored file lost: h1=%s h3=%s(%v)", h1, h3, ok)
	}
}

func TestWorktreeSnapshotSessionRebuildsOnRealIndexMutation(t *testing.T) {
	repo := thRepo(t)
	thAddExclude(t, repo, "/sign.txt")
	thWrite(t, repo, "sign.txt", "A\n")
	thGit(t, repo, "add", "-f", "sign.txt")

	session := NewWorktreeSnapshotSession(repo)
	defer session.Close()

	h1, ok := session.TreeHash()
	if !ok || !thTreeHasBlob(t, repo, h1, "sign.txt") {
		t.Fatalf("1st snapshot missing staged ignored file: %s(%v)", h1, ok)
	}
	thGit(t, repo, "rm", "--cached", "-q", "-f", "sign.txt")

	if vis, known := session.HasVisibleFiles([]string{"sign.txt"}); known || vis {
		t.Fatalf("HasVisibleFiles must fall back after real index mutation, got (%v, %v)", vis, known)
	}
	h2, ok := session.TreeHash()
	want2, okWant2 := WorktreeTreeHash(repo)
	if !ok || !okWant2 || h2 == h1 || h2 != want2 || thTreeHasBlob(t, repo, h2, "sign.txt") {
		t.Fatalf("real index rm --cached not reflected: h1=%s h2=%s(%v) want=%s(%v)", h1, h2, ok, want2, okWant2)
	}
}

func TestWorktreeSnapshotSessionCorruptRealIndexFailsClosed(t *testing.T) {
	t.Run("corrupt-before-init", func(t *testing.T) {
		repo := thRepo(t)
		gd, ok := Dir(repo)
		if !ok {
			t.Fatal("missing git dir")
		}
		idx := filepath.Join(gd, "index")
		corrupt := []byte("garbage-not-an-index")
		if err := os.WriteFile(idx, corrupt, 0o644); err != nil {
			t.Fatal(err)
		}
		session := NewWorktreeSnapshotSession(repo)
		defer session.Close()
		if h, ok := session.TreeHash(); ok || h != "" {
			t.Fatalf("corrupt index must fail closed: %q(%v)", h, ok)
		}
		if raw, err := os.ReadFile(idx); err != nil || !bytes.Equal(raw, corrupt) {
			t.Fatalf("corrupt real index modified: err=%v", err)
		}
	})

	t.Run("corrupt-mid-run", func(t *testing.T) {
		repo := thRepo(t)
		gd, ok := Dir(repo)
		if !ok {
			t.Fatal("missing git dir")
		}
		session := NewWorktreeSnapshotSession(repo)
		defer session.Close()
		if _, ok := session.TreeHash(); !ok {
			t.Fatal("initial TreeHash failed")
		}
		idx := filepath.Join(gd, "index")
		corrupt := []byte("corrupt-mid-run-not-index")
		if err := os.WriteFile(idx, corrupt, 0o644); err != nil {
			t.Fatal(err)
		}
		if h, ok := session.TreeHash(); ok || h != "" {
			t.Fatalf("mid-run corrupt index must fail closed: %q(%v)", h, ok)
		}
		if raw, err := os.ReadFile(idx); err != nil || !bytes.Equal(raw, corrupt) {
			t.Fatalf("corrupt real index modified: err=%v", err)
		}
	})

	t.Run("missing-index-then-created", func(t *testing.T) {
		repo := thRepo(t)
		gd, ok := Dir(repo)
		if !ok {
			t.Fatal("missing git dir")
		}
		if err := os.Remove(filepath.Join(gd, "index")); err != nil {
			t.Fatal(err)
		}
		session := NewWorktreeSnapshotSession(repo)
		defer session.Close()
		h1, ok := session.TreeHash()
		if !ok || h1 != thM0Tree(t, repo) {
			t.Fatalf("missing index snapshot mismatch: %s(%v)", h1, ok)
		}
		thAddExclude(t, repo, "/late.txt")
		thWrite(t, repo, "late.txt", "late\n")
		thGit(t, repo, "add", "-f", "late.txt")
		h2, ok := session.TreeHash()
		want2, okWant2 := WorktreeTreeHash(repo)
		if !ok || !okWant2 || h2 == h1 || h2 != want2 || !thTreeHasBlob(t, repo, h2, "late.txt") {
			t.Fatalf("index created mid-run not reflected: h1=%s h2=%s(%v) want=%s(%v)", h1, h2, ok, want2, okWant2)
		}
	})
}

func TestWorktreeSnapshotSessionHasVisibleFiles(t *testing.T) {
	repo := thRepo(t)
	thWrite(t, repo, "go.mod", "module example.com/demo\n\ngo 1.22\n")
	thWrite(t, repo, "go.sum", "")
	thCommitAll(t, repo, "add go manifests")
	thAddExclude(t, repo, "/go.sum")
	thAddExclude(t, repo, "/ignored.txt")
	thWrite(t, repo, "ignored.txt", "x\n")
	thWrite(t, repo, "untracked.txt", "y\n")

	var nilSession *WorktreeSnapshotSession
	if vis, ok := nilSession.HasVisibleFiles([]string{"go.mod"}); ok || vis {
		t.Fatalf("nil session should return (false, false), got (%v, %v)", vis, ok)
	}

	session := NewWorktreeSnapshotSession(repo)
	defer session.Close()
	if vis, ok := session.HasVisibleFiles([]string{"go.mod"}); ok || vis {
		t.Fatalf("uninitialized session should return (false, false), got (%v, %v)", vis, ok)
	}
	if _, ok := session.TreeHash(); !ok {
		t.Fatal("TreeHash failed")
	}

	cases := []struct {
		name      string
		files     []string
		wantVis   bool
		wantKnown bool
		wantGit   bool
	}{
		{"tracked", []string{"go.mod"}, true, true, true},
		{"tracked-and-ignored", []string{"go.mod", "go.sum"}, true, true, true},
		{"empty-list", nil, false, false, false},
		{"untracked-non-ignored", []string{"go.mod", "untracked.txt"}, false, false, true},
		{"untracked-ignored", []string{"ignored.txt"}, false, false, false},
		{"missing", []string{"nope.txt"}, false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vis, known := session.HasVisibleFiles(tc.files)
			if vis != tc.wantVis || known != tc.wantKnown {
				t.Fatalf("HasVisibleFiles(%v) = (%v, %v), want (%v, %v)", tc.files, vis, known, tc.wantVis, tc.wantKnown)
			}
			if gotGit := VisibleFiles(repo, tc.files); gotGit != tc.wantGit {
				t.Fatalf("VisibleFiles(%v) = %v, want %v", tc.files, gotGit, tc.wantGit)
			}
		})
	}
}
