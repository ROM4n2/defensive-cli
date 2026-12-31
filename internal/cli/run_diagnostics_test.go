package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/output"
	"github.com/ROM4n2/defensive-cli/v5/internal/run"
)

func TestRunGoTimeoutRetainsDiagnostic(t *testing.T) {
	repo := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":          "module example.com/timeoutfixture\n\ngo 1.26\n",
		".dfs.toml":       "[tests]\ncommand = [\"go\", \"test\", \"-count=1\", \"-timeout=100ms\", \"./...\"]\n",
		"timeout_test.go": "package timeoutfixture\nimport \"testing\"\nfunc TestHang(t *testing.T) { for i := 0; i < 20; i++ { go func(){ select{} }() }; select{} }\n",
	} {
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
		t.Fatalf("exit = %d; stdout=%s stderr=%s", code, &stdout, &stderr)
	}
	out := stdout.String()
	for _, want := range []string{"panic: test timed out", "running tests:", "TestHang", "timeout_test.go:3", "FAIL", "line(s) omitted)"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in diagnostic: %s", want, out)
		}
	}
	if strings.Contains(out, "verified:") {
		t.Fatalf("failed run issued verification: %s", out)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "dfs-state.json")); !os.IsNotExist(err) {
		t.Fatalf("failed run should not create a receipt, stat error: %v", err)
	}
	var errLines []string
	for _, line := range strings.Split(strings.TrimSpace(stderr.String()), "\n") {
		if strings.HasPrefix(line, "[BLOCK]") || strings.HasPrefix(line, "[NEXT]") {
			errLines = append(errLines, line)
		}
	}
	if len(errLines) != 2 || !strings.HasPrefix(errLines[0], "[BLOCK]") || !strings.HasPrefix(errLines[1], "[NEXT]") {
		t.Fatalf("block contract violated: %q", stderr.String())
	}
}

func TestEmitRunProgressSuppressesShardPassedNonTTY(t *testing.T) {
	ev := run.ProgressEvent{Kind: run.ProgressShardPassed, ShardID: "pkg/a", Completed: 1, Total: 50}
	var nonTTYBuf strings.Builder
	nonTTY := &output.HeartbeatReporter{Interactive: false}
	emitRunProgress(&nonTTYBuf, nonTTY, ev)
	if nonTTYBuf.Len() != 0 {
		t.Fatalf("non-TTY must suppress ProgressShardPassed spam, got %q", nonTTYBuf.String())
	}
	var ttyBuf strings.Builder
	tty := &output.HeartbeatReporter{Interactive: true}
	emitRunProgress(&ttyBuf, tty, ev)
	if !strings.Contains(ttyBuf.String(), "shard passed: pkg/a (1/50)") {
		t.Fatalf("interactive TTY should keep ProgressShardPassed, got %q", ttyBuf.String())
	}
}
