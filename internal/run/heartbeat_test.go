package run

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func TestRunFastEngineEmitsZeroHeartbeats(t *testing.T) {
	stub := buildEngineStub(t)
	repo, _ := preparePytestStubRepo(t, stub, "")
	previous := progressInterval
	// 200ms flaked under 26-package parallel Windows CPU contention; 30s still
	// catches any regression that emits an immediate/exit heartbeat before the first tick.
	progressInterval = 30 * time.Second
	defer func() { progressInterval = previous }()

	heartbeats := 0
	result := Run(Options{
		ExplicitCwd: repo,
		OnProgress: func(event ProgressEvent) {
			if event.Kind == ProgressHeartbeat {
				heartbeats++
			}
		},
	})
	if result.Kind != KindVerified || result.ExitCode != 0 {
		t.Fatalf("fast run = %+v, want verified/0", result)
	}
	if heartbeats != 0 {
		t.Fatalf("fast engine emitted %d heartbeats, want 0", heartbeats)
	}
	if !strings.Contains(result.Tail, "1 passed") {
		t.Fatalf("tail missing engine output: %q", result.Tail)
	}
}

func TestRunHeartbeatSurfacesPartialOutputWithoutNewline(t *testing.T) {
	stub := buildEngineStub(t)
	repo, _ := preparePytestStubRepo(t, stub, "")
	t.Setenv("DFS_ENGINE_STUB_OUTPUT", "partial-progress...")
	t.Setenv("DFS_ENGINE_STUB_SLEEP", "350ms")
	previous := progressInterval
	progressInterval = 50 * time.Millisecond
	defer func() { progressInterval = previous }()

	var heartbeats []ProgressEvent
	result := Run(Options{
		ExplicitCwd: repo,
		OnProgress: func(event ProgressEvent) {
			if event.Kind == ProgressHeartbeat {
				heartbeats = append(heartbeats, event)
			}
		},
	})
	if result.Kind != KindVerified || result.ExitCode != 0 {
		t.Fatalf("run = %+v, want verified/0", result)
	}
	found := false
	for _, event := range heartbeats {
		if event.HasOutput && strings.Contains(event.LastOutput, "partial-progress") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("heartbeats missing partial no-newline output: %+v", heartbeats)
	}
}

func TestRunAcceptanceClosesChildStdinAndFailsWithoutReceipt(t *testing.T) {
	repo := initTestRepo(t)
	probeSrc := filepath.Join(t.TempDir(), "stdin_probe.go")
	probeBin := filepath.Join(t.TempDir(), "stdin_probe")
	if os.PathSeparator == '\\' {
		probeBin += ".exe"
	}
	src := `package main
import (
	"fmt"
	"io"
	"os"
)
func main() {
	data, _ := io.ReadAll(os.Stdin)
	if string(data) == "fixture\n" {
		fmt.Println("validated input")
		return
	}
	fmt.Println("required input missing")
	os.Exit(3)
}
`
	if err := os.WriteFile(probeSrc, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-o", probeBin, probeSrc).CombinedOutput(); err != nil {
		t.Fatalf("build stdin probe: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte("[tests]\nacceptance_command = "+tomlArray(probeBin)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repo, "add", ".dfs.toml").CombinedOutput(); err != nil {
		t.Fatalf("git add: %v\n%s", err, out)
	}
	if out, err := exec.Command("git", "-C", repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "chore: add stdin acceptance probe").CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, out)
	}

	// Even when the parent has stdin data, process.Run sets cmd.Stdin = nil.
	oldStdin := os.Stdin
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("fixture\n"))
	_ = w.Close()
	os.Stdin = r
	defer func() {
		os.Stdin = oldStdin
		_ = r.Close()
	}()

	result := Run(Options{ExplicitCwd: repo, Acceptance: true})
	if result.Kind != KindBlocked || result.ExitCode != 1 {
		t.Fatalf("acceptance stdin run = %+v, want blocked/1", result)
	}
	if !bytes.Contains([]byte(result.Tail), []byte("required input missing")) {
		t.Fatalf("tail missing probe output: %q", result.Tail)
	}
	if !strings.Contains(result.Reason, "exited 3") {
		t.Fatalf("reason = %q, want exited 3", result.Reason)
	}
	assertNoReceipt(t, repo)
}

func TestRunNonGoPostExitPipeLeakFailsClosedAndLogsEvent(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "leak.go")
	bin := filepath.Join(dir, "leak")
	if os.PathSeparator == '\\' {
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
	if os.Getenv("LEAK_CHILD") == "1" {
		time.Sleep(30 * time.Second)
		return
	}
	c := exec.Command(os.Args[0])
	c.Env = append(os.Environ(), "LEAK_CHILD=1")
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	if err := c.Start(); err != nil {
		os.Exit(2)
	}
	fmt.Println("1 passed in 0.01s")
}
`
	if err := os.WriteFile(src, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-o", bin, src).CombinedOutput(); err != nil {
		t.Fatalf("build leak stub: %v\n%s", err, out)
	}
	repo := initTestRepo(t)
	if err := os.WriteFile(filepath.Join(repo, ".dfs.toml"), []byte("[tests]\ncommand = "+tomlArray(bin)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repo, "add", ".dfs.toml").CombinedOutput(); err != nil {
		t.Fatalf("git add: %v\n%s", err, out)
	}
	if out, err := exec.Command("git", "-C", repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "chore: leak stub").CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, out)
	}

	prev := runPostExitWaitDelay
	runPostExitWaitDelay = 150 * time.Millisecond
	defer func() { runPostExitWaitDelay = prev }()

	res := Run(Options{ExplicitCwd: repo, Version: "5.1.0"})
	if res.ExitCode != 1 || res.Kind != KindBlocked {
		t.Fatalf("expected fail-closed block on post-exit pipe leak, got %+v", res)
	}
	if !strings.Contains(res.Reason, "cleanup incomplete") {
		t.Fatalf("expected cleanup incomplete reason, got %q", res.Reason)
	}
	assertNoReceipt(t, repo)
	events := storage.LoadCLIEvents(storage.CLIEventsPath(filepath.Join(repo, ".git")))
	found := false
	for _, ev := range events {
		if ev.Kind == storage.CLIEventCleanupIncomplete {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected cleanup_incomplete CLI event, got %+v", events)
	}
}
