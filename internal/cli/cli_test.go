package cli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("stdout closed")
}

func initCLIRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	gitConfig := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(gitConfig, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+gitConfig)
	runGit := func(args ...string) {
		t.Helper()
		command := exec.Command("git", append([]string{"-C", repo}, args...)...)
		command.Env = env
		if combined, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, combined)
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.name", "Test User")
	runGit("config", "user.email", "test@example.invalid")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# Sample\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "chore: seed")
	return repo
}

func assertHookWriteFailure(t *testing.T, code int, stderr string) {
	t.Helper()
	if code != 1 {
		t.Fatalf("code = %d, stderr = %q", code, stderr)
	}
	lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "[BLOCK] failed to write Stop hook JSON: ") ||
		!strings.HasPrefix(lines[1], "[NEXT] ") {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestClaudeHookJSONWriteFailureReturnsBlock(t *testing.T) {
	repo := initCLIRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "dirty.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	code := Main([]string{"-C", repo, "check", "--mode", "stop", "--claude-hook"}, failingWriter{}, &stderr)
	assertHookWriteFailure(t, code, stderr.String())
	state, err := os.ReadFile(filepath.Join(repo, ".git", "dfs-state.json"))
	if err != nil || !strings.Contains(string(state), `"fail_count": 1`) {
		t.Fatalf("state = %q, err = %v", state, err)
	}
}

func TestClaudeHookErrorJSONWriteFailureReturnsBlock(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte("[tests\ncommand = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	code := Main([]string{"-C", repo, "check", "--mode", "stop", "--claude-hook"}, failingWriter{}, &stderr)
	assertHookWriteFailure(t, code, stderr.String())
}
