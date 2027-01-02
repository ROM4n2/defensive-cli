package e2e

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCacheDefaultTerminalEnvChangeBlocks(t *testing.T) {
	e2eParallel(t)
	repo := initRepo(t, filepath.Join(t.TempDir(), "repo"))
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/termcache\n\ngo 1.24.0\n")
	writeFile(t, filepath.Join(repo, ".dfs.toml"), `
[tests]
command = ["go", "test", "-count=1", "./..."]

[tests.cache]
max_full_entries = 4
`)
	writeFile(t, filepath.Join(repo, "a", "a.go"), "package a\n")
	writeFile(t, filepath.Join(repo, "a", "a_test.go"), `package a

import ("os"; "testing")
func TestTermCompatibility(t *testing.T) {
	if os.Getenv("TERM") == "dumb" {
		t.Fatal("terminal compatibility regression")
	}
}
`)
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "seed terminal test")
	// Keep the worktree dirty but identical throughout so Stop cannot take the
	// clean-worktree shortcut and the only changed test input is TERM.
	writeFile(t, filepath.Join(repo, "a", "a.go"), "package a\n// verified edit\n")

	stable := withEnv(map[string]string{"TERM": "xterm"})
	runCLI(t, repo, 0, []string{"run"}, withUnset(unsetCIEnv()...), stable)
	hit := runCLI(t, repo, 0, []string{"run"}, withUnset(unsetCIEnv()...), stable)
	if !strings.Contains(hit.Stdout, "reused: all @ tree ") {
		t.Fatalf("identical environment should still reuse: %s", hit.Stdout)
	}
	runCLI(t, repo, 0, []string{"check", "--mode", "stop"}, withUnset(unsetCIEnv()...), stable)

	changed := withEnv(map[string]string{"TERM": "dumb"})
	bad := runCLI(t, repo, 1, []string{"run"}, withUnset(unsetCIEnv()...), changed)
	if strings.Contains(bad.Stdout, "reused:") || !strings.Contains(bad.Stdout+bad.Stderr, "terminal compatibility regression") {
		t.Fatalf("TERM change must run actual test and surface its failure: %s\n%s", bad.Stdout, bad.Stderr)
	}
	runCLI(t, repo, 1, []string{"check", "--mode", "stop"}, withUnset(unsetCIEnv()...), changed)

	oracle := runProcess(t, repo, "go", []string{"test", "-count=1", "./..."}, isolatedGitEnv(map[string]string{"TERM": "dumb"}), 60*time.Second)
	if oracle.Code != 1 || !strings.Contains(oracle.Stdout+oracle.Stderr, "terminal compatibility regression") {
		t.Fatalf("native full suite disagrees: %+v", oracle)
	}
}
