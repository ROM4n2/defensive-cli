package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnknownConfigKeyIncludesVersionHint(t *testing.T) {
	repo := t.TempDir()
	files := map[string]string{
		"go.mod":    "module example.com/unknownkey\n\ngo 1.26\n",
		".dfs.toml": "[tests]\nfuture_flag = true\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	var stdout, stderr strings.Builder
	if code := Main([]string{"-C", repo, "run"}, &stdout, &stderr); code != 1 {
		t.Fatalf("expected exit 1, got %d; stdout=%s stderr=%s", code, &stdout, &stderr)
	}
	wantHint := "dfs-cli " + version + " — check 'dfs-cli --version' or upgrade if .dfs.toml uses newer keys"
	if !strings.Contains(stderr.String(), wantHint) {
		t.Fatalf("missing version hint %q in stderr: %q", wantHint, stderr.String())
	}

	// Syntax error must NOT include the version-mismatch hint.
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte("[tests\ncommand = [\"go\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := Main([]string{"-C", repo, "run"}, &stdout, &stderr); code != 1 {
		t.Fatalf("expected exit 1 for syntax error, got %d", code)
	}
	if strings.Contains(stderr.String(), "uses newer keys") {
		t.Fatalf("syntax error should not print version-mismatch hint: %q", stderr.String())
	}
}
