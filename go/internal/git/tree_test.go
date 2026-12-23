package git

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func thGitOptional(repo string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_EDITOR=true")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func thGit(t *testing.T, repo string, args ...string) string {
	t.Helper()
	out, err := thGitOptional(repo, args...)
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(out)
}

func thWrite(t *testing.T, repo, rel, body string) {
	t.Helper()
	path := filepath.Join(repo, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func thCommitAll(t *testing.T, repo, msg string) {
	t.Helper()
	thGit(t, repo, "add", "-A")
	thGit(t, repo, "commit", "-q", "-m", msg)
}

func thRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	thGit(t, repo, "init", "-q", "-b", "main")
	for _, kv := range [][2]string{{"user.name", "Tree Test"}, {"user.email", "tree@example.invalid"}, {"commit.gpgsign", "false"}, {"core.autocrlf", "false"}} {
		thGit(t, repo, "config", kv[0], kv[1])
	}
	thWrite(t, repo, "base.txt", "base-A\n")
	thCommitAll(t, repo, "init")
	return repo
}

func thAddExclude(t *testing.T, repo, pattern string) {
	t.Helper()
	p := thGit(t, repo, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude")
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(pattern + "\n"); err != nil {
		t.Fatal(err)
	}
}

// thM0Tree computes the legacy throwaway empty-index tree independently of WorktreeTreeHash.
func thM0Tree(t *testing.T, repo string) string {
	t.Helper()
	env := append(withoutEnv(os.Environ(), "GIT_INDEX_FILE"), "GIT_INDEX_FILE="+filepath.Join(t.TempDir(), "index"))
	run := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("legacy git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("add", "-A")
	return run("write-tree")
}

func thTreeHasBlob(t *testing.T, repo, tree, rel string) bool {
	t.Helper()
	got, err := thGitOptional(repo, "rev-parse", tree+":"+rel)
	if err != nil {
		return false
	}
	want := thGit(t, repo, "hash-object", "--path="+rel, filepath.Join(repo, filepath.FromSlash(rel)))
	return strings.TrimSpace(got) == want
}

func thIndexFingerprint(t *testing.T, repo string) string {
	t.Helper()
	gd, ok := Dir(repo)
	if !ok {
		t.Fatal("git dir missing")
	}
	idx := filepath.Join(gd, "index")
	data, err := os.ReadFile(idx)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(idx)
	if err != nil {
		t.Fatal(err)
	}
	_, lockErr := os.Stat(filepath.Join(gd, "index.lock"))
	return fmt.Sprintf("%x:%d:%v", sha256.Sum256(data), st.ModTime().UnixNano(), lockErr == nil)
}

func TestWorktreeTreeHashCommittedThenExcluded(t *testing.T) {
	for _, kind := range []string{"local-exclude", "gitignore"} {
		t.Run(kind, func(t *testing.T) {
			repo := thRepo(t)
			thWrite(t, repo, "cign.txt", "A\n")
			thCommitAll(t, repo, "add cign")
			if kind == "local-exclude" {
				thAddExclude(t, repo, "/cign.txt")
			} else {
				thWrite(t, repo, ".gitignore", "cign.txt\n")
				thCommitAll(t, repo, "ignore cign")
			}
			thAddExclude(t, repo, "/u.log")
			thWrite(t, repo, "u.log", "untracked\n")
			thWrite(t, repo, "cign.txt", "B\n")
			before := thIndexFingerprint(t, repo)
			got, ok := WorktreeTreeHash(repo)
			if !ok || !thTreeHasBlob(t, repo, got, "cign.txt") {
				t.Fatalf("snapshot omitted tracked ignored worktree blob (ok=%v, tree=%s)", ok, got)
			}
			if thTreeHasBlob(t, repo, got, "u.log") {
				t.Fatal("untracked ignored file must stay excluded from snapshot")
			}
			if legacy := thM0Tree(t, repo); got == legacy {
				t.Fatalf("tracked ignored path was omitted: hash equals legacy %s", legacy)
			}
			if after := thIndexFingerprint(t, repo); before != after {
				t.Fatalf("real index mutated: %s -> %s", before, after)
			}
			if again, ok := WorktreeTreeHash(repo); !ok || again != got {
				t.Fatalf("snapshot not stable: %s vs %s (%v)", got, again, ok)
			}
			if err := os.Remove(filepath.Join(repo, "cign.txt")); err != nil {
				t.Fatal(err)
			}
			if deleted, ok := WorktreeTreeHash(repo); !ok || deleted == got {
				t.Fatalf("deleting tracked ignored file must change snapshot: %s -> %s (%v)", got, deleted, ok)
			}
		})
	}
}

func TestWorktreeTreeHashStagedIgnoredNew(t *testing.T) {
	repo := thRepo(t)
	thAddExclude(t, repo, "/sign.txt")
	thWrite(t, repo, "sign.txt", "A\n")
	thGit(t, repo, "add", "-f", "sign.txt")
	thWrite(t, repo, "sign.txt", "B\n")
	got, ok := WorktreeTreeHash(repo)
	if !ok || !thTreeHasBlob(t, repo, got, "sign.txt") {
		t.Fatalf("staged ignored path missing worktree blob (ok=%v, tree=%s)", ok, got)
	}
	thGit(t, repo, "rm", "--cached", "-q", "-f", "sign.txt")
	if afterRm, ok := WorktreeTreeHash(repo); !ok || afterRm == got || thTreeHasBlob(t, repo, afterRm, "sign.txt") {
		t.Fatalf("git rm --cached must drop ignored path from snapshot (ok=%v, after=%s)", ok, afterRm)
	} else if legacy := thM0Tree(t, repo); afterRm != legacy {
		t.Fatalf("rm --cached ignored snapshot %s differs from worktree-only %s", afterRm, legacy)
	}
}

func TestWorktreeTreeHashWorktreeContentSemantics(t *testing.T) {
	t.Run("staged-vs-worktree-and-index-only-add", func(t *testing.T) {
		repo := thRepo(t)
		thWrite(t, repo, "base.txt", "staged-B\n")
		thGit(t, repo, "add", "base.txt")
		thWrite(t, repo, "base.txt", "worktree-C\n")
		got, ok := WorktreeTreeHash(repo)
		if !ok || !thTreeHasBlob(t, repo, got, "base.txt") || got != thM0Tree(t, repo) {
			t.Fatalf("snapshot must hash worktree C: got=%s ok=%v", got, ok)
		}
		thGit(t, repo, "add", "base.txt")
		if afterAdd, ok := WorktreeTreeHash(repo); !ok || afterAdd != got {
			t.Fatalf("index-only git add changed snapshot: %s -> %s", got, afterAdd)
		}
	})
	for _, flag := range []string{"--skip-worktree", "--assume-unchanged"} {
		t.Run(flag, func(t *testing.T) {
			repo := thRepo(t)
			thGit(t, repo, "update-index", flag, "base.txt")
			thWrite(t, repo, "base.txt", "flagged-worktree-change\n")
			got, ok := WorktreeTreeHash(repo)
			if !ok || !thTreeHasBlob(t, repo, got, "base.txt") || got != thM0Tree(t, repo) {
				t.Fatalf("flagged entry ignored worktree content: got=%s ok=%v", got, ok)
			}
		})
	}
	t.Run("sparse-absent-intent-to-add-and-unborn-head", func(t *testing.T) {
		repo := thRepo(t)
		thWrite(t, repo, "absent.txt", "sparse\n")
		thCommitAll(t, repo, "add absent")
		thGit(t, repo, "update-index", "--skip-worktree", "absent.txt")
		if err := os.Remove(filepath.Join(repo, "absent.txt")); err != nil {
			t.Fatal(err)
		}
		thWrite(t, repo, "ita.txt", "intent\n")
		thGit(t, repo, "add", "-N", "ita.txt")
		if got, ok := WorktreeTreeHash(repo); !ok || got != thM0Tree(t, repo) {
			t.Fatalf("sparse-absent or intent-to-add snapshot mismatch: got=%s ok=%v", got, ok)
		}
		fresh := t.TempDir()
		thGit(t, fresh, "init", "-q", "-b", "main")
		thWrite(t, fresh, "new.py", "x = 1\n")
		thGit(t, fresh, "add", "new.py")
		if got, ok := WorktreeTreeHash(fresh); !ok || got != thM0Tree(t, fresh) || !thTreeHasBlob(t, fresh, got, "new.py") {
			t.Fatalf("unborn HEAD staged snapshot wrong: got=%s ok=%v", got, ok)
		}
	})
}

func TestWorktreeTreeHashLeavesRealIndexUntouched(t *testing.T) {
	repo := thRepo(t)
	thWrite(t, repo, "base.txt", "base\n")
	thCommitAll(t, repo, "base")
	thGit(t, repo, "checkout", "-q", "-b", "side")
	thWrite(t, repo, "base.txt", "side\n")
	thCommitAll(t, repo, "side")
	thGit(t, repo, "checkout", "-q", "main")
	thWrite(t, repo, "base.txt", "main\n")
	thCommitAll(t, repo, "main")
	if mergeOut, err := thGitOptional(repo, "-c", "merge.ff=false", "merge", "--no-edit", "side"); err == nil || !strings.Contains(mergeOut, "CONFLICT") {
		t.Fatalf("expected real merge conflict, got err=%v out=%s", err, mergeOut)
	}
	thWrite(t, repo, "other.txt", "other-base\n")
	thGit(t, repo, "add", "other.txt")
	thGit(t, repo, "update-index", "--skip-worktree", "other.txt")
	thWrite(t, repo, "other.txt", "other-worktree-mod\n")
	unmergedBefore := thGit(t, repo, "ls-files", "-u")
	if unmergedBefore == "" {
		t.Fatal("fixture must have unmerged entries")
	}
	// Run git status outside the fingerprint window because git status itself refreshes the real index mtime.
	statusBefore := thGit(t, repo, "status", "--porcelain", "-z", "-uall")
	before := thIndexFingerprint(t, repo)
	got, ok := WorktreeTreeHash(repo)
	after := thIndexFingerprint(t, repo)
	if !ok || got != thM0Tree(t, repo) {
		t.Fatalf("conflict+skip-worktree snapshot = %s ok=%v, legacy=%s", got, ok, thM0Tree(t, repo))
	}
	if after != before {
		t.Fatalf("real index changed across snapshot: %s -> %s", before, after)
	}
	if statusAfter := thGit(t, repo, "status", "--porcelain", "-z", "-uall"); statusAfter != statusBefore {
		t.Fatalf("git status changed across snapshot:\n%q\nvs\n%q", statusBefore, statusAfter)
	}
	if unmergedAfter := thGit(t, repo, "ls-files", "-u"); unmergedAfter != unmergedBefore {
		t.Fatalf("real index conflict stages modified:\n%s\nvs\n%s", unmergedBefore, unmergedAfter)
	}
}

func TestWorktreeTreeHashFailsClosedOnBadIndex(t *testing.T) {
	for _, tc := range []struct {
		name string
		body []byte
	}{{"garbage", []byte("garbage-not-index")}, {"zero-byte", []byte{}},
		{"truncated-dirc", []byte("DIRC\x00\x00\x00\x02\x00\x00\x00\x01")}} {
		t.Run(tc.name, func(t *testing.T) {
			repo := thRepo(t)
			gd, ok := Dir(repo)
			if !ok {
				t.Fatal("no git dir")
			}
			idx := filepath.Join(gd, "index")
			if err := os.WriteFile(idx, tc.body, 0o644); err != nil {
				t.Fatal(err)
			}
			rawBefore, err := os.ReadFile(idx)
			if err != nil {
				t.Fatal(err)
			}
			if hash, ok := WorktreeTreeHash(repo); ok || hash != "" {
				t.Fatalf("corrupt index must fail closed: hash=%q ok=%v", hash, ok)
			}
			if rawAfter, err := os.ReadFile(idx); err != nil || !bytes.Equal(rawBefore, rawAfter) {
				t.Fatalf("corrupt real index was modified: err=%v", err)
			}
		})
	}
	t.Run("missing-index-file-is-fresh-start", func(t *testing.T) {
		repo := thRepo(t)
		gd, ok := Dir(repo)
		if !ok {
			t.Fatal("no git dir")
		}
		if err := os.Remove(filepath.Join(gd, "index")); err != nil {
			t.Fatal(err)
		}
		if got, ok := WorktreeTreeHash(repo); !ok || got != thM0Tree(t, repo) {
			t.Fatalf("missing real index should build from worktree: got=%s ok=%v", got, ok)
		}
	})
}

func TestWorktreeTreeHashLinkedWorktreeIsolation(t *testing.T) {
	main := thRepo(t)
	thWrite(t, main, "cw.txt", "A\n")
	thCommitAll(t, main, "add cw")
	linked := filepath.Join(t.TempDir(), "linked")
	thGit(t, main, "worktree", "add", "-q", "-b", "wbranch", linked)
	thAddExclude(t, linked, "/cw.txt")
	thWrite(t, linked, "cw.txt", "B-linked\n")
	mainBefore, linkedBefore := thIndexFingerprint(t, main), thIndexFingerprint(t, linked)
	m1, ok1 := WorktreeTreeHash(main)
	l1, ok2 := WorktreeTreeHash(linked)
	if !ok1 || !ok2 || m1 == l1 || !thTreeHasBlob(t, linked, l1, "cw.txt") {
		t.Fatalf("linked snapshot hashes wrong: m=%s(%v) l=%s(%v)", m1, ok1, l1, ok2)
	}
	thWrite(t, linked, "cw.txt", "C-linked-again\n")
	m2, ok1 := WorktreeTreeHash(main)
	l2, ok2 := WorktreeTreeHash(linked)
	if !ok1 || !ok2 || m2 != m1 || l2 == l1 || !thTreeHasBlob(t, linked, l2, "cw.txt") {
		t.Fatalf("cross-worktree hash leaked: m1=%s m2=%s l1=%s l2=%s", m1, m2, l1, l2)
	}
	if thIndexFingerprint(t, main) != mainBefore || thIndexFingerprint(t, linked) != linkedBefore {
		t.Fatal("linked or main real index was modified by snapshots")
	}
}
