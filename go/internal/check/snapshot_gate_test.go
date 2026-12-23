package check

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/go/internal/git"
	"github.com/ROM4n2/defensive-cli/go/internal/storage"
)

func w1CheckGit(t *testing.T, repo string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func w1CheckExclude(t *testing.T, repo, pattern string) {
	t.Helper()
	gd, ok := git.Dir(repo)
	if !ok {
		t.Fatal("no git dir")
	}
	f, err := os.OpenFile(filepath.Join(gd, "info", "exclude"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(pattern + "\n"); err != nil {
		t.Fatal(err)
	}
}

func w1CheckSeedReceipt(t *testing.T, repo string) string {
	t.Helper()
	gd, ok := git.Dir(repo)
	if !ok {
		t.Fatal("no git dir")
	}
	tree, ok := git.WorktreeTreeHash(repo)
	if !ok {
		t.Fatal("WorktreeTreeHash failed")
	}
	statePath := storage.StatePath(gd)
	if err := storage.Save(statePath, storage.Record{
		TreeHash: tree, Target: "all", VerifiedAt: "2026-12-23T00:00:00+00:00",
	}); err != nil {
		t.Fatal(err)
	}
	return statePath
}

func TestStopRejectsChangedIgnoredTrackedTreeAndCorruptIndex(t *testing.T) {
	for _, staged := range []bool{false, true} {
		name := "committed-ignored"
		repo := initCheckRepo(t, "[tests]\ncommand = [\"git\", \"--version\"]\n")
		file := "cign.txt"
		if staged {
			name = "staged-ignored"
			file = "sign.txt"
			w1CheckExclude(t, repo, "/"+file)
			writeRepoFile(t, repo, file, "A\n")
			w1CheckGit(t, repo, "add", "-f", file)
		} else {
			writeRepoFile(t, repo, file, "A\n")
			w1CheckGit(t, repo, "add", file)
			w1CheckGit(t, repo, "commit", "-qm", "add cign")
			w1CheckExclude(t, repo, "/"+file)
		}
		statePath := w1CheckSeedReceipt(t, repo)
		if res := Stop(Options{ExplicitCwd: repo}); res.ExitCode != 0 {
			t.Fatalf("%s unchanged receipt should allow before edit: %+v", name, res)
		}
		writeRepoFile(t, repo, file, "B\n")
		if res := Stop(Options{ExplicitCwd: repo}); res.ExitCode != 1 || !strings.Contains(res.Reason, "worktree does not match") {
			t.Fatalf("%s Stop must block changed ignored file: %+v", name, res)
		}
		if !staged {
			if got := storage.Load(statePath).FailCount; got != 1 {
				t.Fatalf("FailCount = %d, want 1", got)
			}
		}
	}

	t.Run("corrupt-real-index-stop-fails-closed", func(t *testing.T) {
		repo := initCheckRepo(t, "[tests]\ncommand = [\"git\", \"--version\"]\n")
		if err := os.WriteFile(filepath.Join(repo, ".git", "index"), []byte("garbage"), 0o644); err != nil {
			t.Fatal(err)
		}
		if res := Stop(Options{ExplicitCwd: repo}); res.ExitCode != 1 || res.Reason == "" {
			t.Fatalf("corrupt index Stop must fail closed: %+v", res)
		}
	})
}
