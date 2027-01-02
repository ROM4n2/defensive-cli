package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestHeartbeatNonTTYE2EPostExitPipeLeakBlocksCleanly(t *testing.T) {
	e2eParallel(t)
	repo := t.TempDir()
	runGit(t, repo, "init", "-b", "main")
	runGit(t, repo, "config", "user.name", "E2E")
	runGit(t, repo, "config", "user.email", "e2e@example.com")

	stubDir := t.TempDir()
	src := filepath.Join(stubDir, "leak.go")
	bin := filepath.Join(stubDir, "leak")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	code := `package main
import (
	"fmt"
	"os"
	"os/exec"
	"time"
)
func main() {
	if os.Getenv("E2E_LEAK_CHILD") == "1" {
		time.Sleep(30 * time.Second)
		return
	}
	c := exec.Command(os.Args[0])
	c.Env = append(os.Environ(), "E2E_LEAK_CHILD=1")
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	if err := c.Start(); err != nil {
		os.Exit(2)
	}
	fmt.Println("1 passed in 0.01s")
}
`
	writeFile(t, src, code)
	cmd := exec.Command("go", "build", "-o", bin, src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build leak stub: %v\n%s", err, out)
	}
	writeFile(t, filepath.Join(repo, ".dfs.toml"), fmt.Sprintf("[tests]\ncommand = [%q]\n", filepath.ToSlash(bin)))
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "seed leak e2e")

	res := runCLI(t, repo, 1, []string{"run"}, withUnset(unsetCIEnv()...))
	if !strings.Contains(res.Stderr, "cleanup incomplete") {
		t.Fatalf("expected post-exit cleanup incomplete block, stderr=%q", res.Stderr)
	}
	// Non-TTY run exiting ~5s after main exit must NOT emit routine [RUN] spam.
	if strings.Contains(res.Stderr, "[RUN]") {
		t.Fatalf("unexpected non-TTY routine heartbeat during 5s post-exit grace: %q", res.Stderr)
	}
	// Verify telemetry recorded cleanup_incomplete (never misleading heartbeat_stalled).
	events := runCLI(t, repo, 0, []string{"inspect", "--events"})
	if !strings.Contains(events.Stdout, "cleanup_incomplete") {
		t.Fatalf("expected cleanup_incomplete event:\n%s", events.Stdout)
	}
	if strings.Contains(events.Stdout, "heartbeat_stalled") {
		t.Fatalf("must not record misleading heartbeat_stalled:\n%s", events.Stdout)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "dfs-state.json")); err == nil {
		t.Fatalf("failed post-exit cleanup must not issue a receipt")
	}
}
