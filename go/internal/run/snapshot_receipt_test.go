package run

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ROM4n2/defensive-cli/go/internal/git"
	"github.com/ROM4n2/defensive-cli/go/internal/storage"
)

// TestW1SnapshotProbeProcess is a subprocess helper only when DFS_W1_SNAP_PROBE=1.
func TestW1SnapshotProbeProcess(t *testing.T) {
	if os.Getenv("DFS_W1_SNAP_PROBE") != "1" {
		return
	}
	if ready := os.Getenv("DFS_W1_SNAP_READY"); ready != "" {
		if err := os.WriteFile(ready, []byte("ready\n"), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(3)
		}
	}
	if release := os.Getenv("DFS_W1_SNAP_RELEASE"); release != "" {
		deadline := time.Now().Add(30 * time.Second)
		for {
			if _, err := os.Stat(release); err == nil {
				break
			}
			if time.Now().After(deadline) {
				fmt.Fprintln(os.Stderr, "probe release timeout")
				os.Exit(2)
			}
			time.Sleep(15 * time.Millisecond)
		}
	}
	fmt.Println("w1 snapshot probe ok")
	os.Exit(0)
}

func w1RunGit(t *testing.T, repo string, args ...string) string {
	t.Helper()
	out, err := w1RunGitErr(repo, args...)
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(out)
}

func w1RunGitErr(repo string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func w1RunWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func w1RunCommitConfig(t *testing.T, repo string) {
	t.Helper()
	for _, kv := range [][2]string{{"user.name", "Run Tree Test"}, {"user.email", "run-tree@example.invalid"}, {"commit.gpgsign", "false"}, {"core.autocrlf", "false"}} {
		w1RunGit(t, repo, "config", kv[0], kv[1])
	}
}

func w1RunAppendExclude(t *testing.T, repo, pattern string) {
	t.Helper()
	gd, ok := git.Dir(repo)
	if !ok {
		t.Fatal("git dir missing")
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

func w1RunRepoWithProbe(t *testing.T) string {
	t.Helper()
	repo := initTestRepo(t)
	w1RunCommitConfig(t, repo)
	w1RunWrite(t, filepath.Join(repo, "cign.txt"), "A\n")
	argv := tomlArray(os.Args[0], "-test.run=^TestW1SnapshotProbeProcess$")
	w1RunWrite(t, filepath.Join(repo, ".dfs.toml"), "[tests]\ncommand = "+argv+"\nrun_timeout_s = 60\n")
	w1RunGit(t, repo, "add", "-A")
	w1RunGit(t, repo, "commit", "-qm", "seed probe repo")
	w1RunAppendExclude(t, repo, "/cign.txt")
	return repo
}

func w1RunLegacyM0Tree(t *testing.T, repo string) string {
	t.Helper()
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(t.TempDir(), "empty-index")}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_INDEX_FILE=") {
			env = append(env, kv)
		}
	}
	runGitEnv := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("legacy %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGitEnv("add", "-A")
	return runGitEnv("write-tree")
}

func w1RunBaseline(t *testing.T, repo string) ([]byte, string) {
	t.Helper()
	base := Run(Options{ExplicitCwd: repo})
	if base.ExitCode != 0 || base.Kind != KindVerified {
		t.Fatalf("baseline run = %+v", base)
	}
	data, err := os.ReadFile(filepath.Join(repo, ".git", "dfs-state.json"))
	if err != nil {
		t.Fatal(err)
	}
	return data, base.TreeHash
}

func TestRunTrackedIgnoredSnapshotReceiptAndCorruptIndex(t *testing.T) {
	t.Setenv("DFS_W1_SNAP_PROBE", "1")
	t.Run("signs-tree-including-ignored-tracked-and-blocks-mid-run-change", func(t *testing.T) {
		repo := w1RunRepoWithProbe(t)
		statePath := filepath.Join(repo, ".git", "dfs-state.json")
		baseState, baseTree := w1RunBaseline(t, repo)
		blob, err := w1RunGitErr(repo, "rev-parse", baseTree+":cign.txt")
		wantBlob := w1RunGit(t, repo, "hash-object", "--path=cign.txt", filepath.Join(repo, "cign.txt"))
		if err != nil || strings.TrimSpace(blob) != wantBlob {
			t.Fatalf("signed tree %s lacks cign.txt worktree blob (blob=%q err=%v)", baseTree, blob, err)
		}
		ready := filepath.Join(t.TempDir(), "ready")
		release := filepath.Join(filepath.Dir(ready), "release")
		t.Setenv("DFS_W1_SNAP_READY", ready)
		t.Setenv("DFS_W1_SNAP_RELEASE", release)
		done := make(chan error, 1)
		go func() {
			deadline := time.Now().Add(20 * time.Second)
			for {
				if _, err := os.Stat(ready); err == nil {
					break
				}
				if time.Now().After(deadline) {
					_ = os.WriteFile(release, []byte("timeout-release\n"), 0o644)
					done <- fmt.Errorf("probe never became ready")
					return
				}
				time.Sleep(15 * time.Millisecond)
			}
			werr := os.WriteFile(filepath.Join(repo, "cign.txt"), []byte("B-mid-run\n"), 0o644)
			_ = os.WriteFile(release, []byte("go\n"), 0o644)
			done <- werr
		}()
		res := Run(Options{ExplicitCwd: repo})
		werr := <-done
		if werr != nil {
			t.Fatalf("watcher failed: %v", werr)
		}
		if res.ExitCode != 1 || !strings.Contains(res.Reason, "worktree changed while tests were running") {
			t.Fatalf("mid-run tracked ignored mutation must block run: %+v", res)
		}
		if afterState, err := os.ReadFile(statePath); err != nil || !bytes.Equal(afterState, baseState) {
			t.Fatalf("old receipt must remain untouched: err=%v equal=%v", err, bytes.Equal(afterState, baseState))
		}
	})
	t.Run("corrupt-real-index-blocks-before-engine-and-keeps-receipt", func(t *testing.T) {
		repo := w1RunRepoWithProbe(t)
		statePath := filepath.Join(repo, ".git", "dfs-state.json")
		baseState, _ := w1RunBaseline(t, repo)
		w1RunWrite(t, filepath.Join(repo, ".git", "index"), "garbage")
		res := Run(Options{ExplicitCwd: repo})
		if res.ExitCode != 1 || !strings.Contains(res.Reason, "cannot compute the worktree tree hash") {
			t.Fatalf("corrupt real index must block run snapshot: %+v", res)
		}
		if afterState, err := os.ReadFile(statePath); err != nil || !bytes.Equal(afterState, baseState) {
			t.Fatalf("receipt changed on failed snapshot: err=%v", err)
		}
	})
	t.Run("legacy-m0-hash-progress-ignored-on-affected-tree", func(t *testing.T) {
		stub := buildEngineStub(t)
		repo, stubPath := preparePytestStubRepo(t, stub, "resume = true\nrun_timeout_s = 0")
		w1RunCommitConfig(t, repo)
		w1RunWrite(t, filepath.Join(repo, "cign.txt"), "A\n")
		w1RunGit(t, repo, "add", "cign.txt")
		w1RunGit(t, repo, "commit", "-qm", "add cign")
		w1RunAppendExclude(t, repo, "/cign.txt")
		w1RunWrite(t, filepath.Join(repo, "cign.txt"), "B\n")
		legacyTree := w1RunLegacyM0Tree(t, repo)
		currentTree, ok := git.WorktreeTreeHash(repo)
		if !ok || currentTree == legacyTree {
			t.Fatalf("fixture must produce an affected tree: new=%s legacy=%s ok=%v", currentTree, legacyTree, ok)
		}
		t.Setenv("DFS_ENGINE_STUB_COLLECT_OUTPUT", "tests/test_a.py::test_a\ntests/test_b.py::test_b\n")
		counter := filepath.Join(t.TempDir(), "counter.txt")
		t.Setenv("DFS_ENGINE_STUB_COUNTER", counter)
		writeProgress(t, repo, storage.ProgressRecord{
			SchemaVersion: "1", TreeHash: legacyTree, Command: []string{stubPath, "-q"},
			Completed: []string{"tests/test_a.py"}, Evidence: map[string]int{"tests/test_a.py": 2},
		})
		result, events := runResumeEvents(t, repo)
		if result.Kind != KindVerified || result.ExitCode != 0 || result.TreeHash != currentTree {
			t.Fatalf("resume run = %+v, want verified tree %s", result, currentTree)
		}
		if hasEvent(events, ProgressResumeSkipped, "") ||
			!hasEvent(events, ProgressShardPassed, "tests/test_a.py") ||
			!hasEvent(events, ProgressShardPassed, "tests/test_b.py") {
			t.Fatalf("legacy M0 progress must not resume shards on new tree domain: %+v", events)
		}
		if got := countLines(t, counter); got != 3 {
			t.Fatalf("engine starts = %d, want collect+a+b = 3", got)
		}
	})
}
