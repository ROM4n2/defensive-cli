package process

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRunPostExitWaitDelayReapsOrphanPipeHolder(t *testing.T) {
	pidfile := filepath.Join(t.TempDir(), "pids.txt")
	request := helperRequest("tree-root", helperPidfile, pidfile, helperTreeExit, "1")
	request.Dir = t.TempDir()
	request.PostExitWaitDelay = 150 * time.Millisecond

	started := time.Now()
	result, err := Run(context.Background(), request)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("unexpected start error: %v", err)
	}
	if result.Outcome != OutcomeCompleted || result.ExitCode != 0 {
		t.Fatalf("Outcome = %v ExitCode = %d, want completed/0", result.Outcome, result.ExitCode)
	}
	if result.CleanupError == nil || !strings.Contains(result.CleanupError.Error(), "output streams stayed open") {
		t.Fatalf("expected post-exit CleanupError, got %v", result.CleanupError)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("post-exit wait delay took %s, want bounded return", elapsed)
	}
	assertPidsGone(t, readPids(t, pidfile))
}

func TestRunPostExitWaitDelayAllowsNormalFastExit(t *testing.T) {
	request := helperRequest("streams")
	request.Dir = t.TempDir()
	request.PostExitWaitDelay = 200 * time.Millisecond

	result, err := Run(context.Background(), request)
	if err != nil {
		t.Fatalf("unexpected start error: %v", err)
	}
	if result.Outcome != OutcomeCompleted || result.ExitCode != 7 {
		t.Fatalf("Outcome = %v ExitCode = %d, want completed/7", result.Outcome, result.ExitCode)
	}
	if result.CleanupError != nil {
		t.Fatalf("unexpected cleanup error: %v", result.CleanupError)
	}
	if result.Stdout != "stdout-line" || result.Stderr != "stderr-line" {
		t.Fatalf("streams = (%q, %q), want (stdout-line, stderr-line)", result.Stdout, result.Stderr)
	}
}

func TestRunHeartbeatReportsMainExitedWhileDescendantHoldsPipes(t *testing.T) {
	pidfile := filepath.Join(t.TempDir(), "pids.txt")
	request := helperRequest("tree-root", helperPidfile, pidfile, helperTreeExit, "1")
	request.Dir = t.TempDir()
	request.Heartbeat = 40 * time.Millisecond
	request.PostExitWaitDelay = 300 * time.Millisecond

	var (
		mu         sync.Mutex
		mainExited bool
	)
	request.OnHeartbeat = func(hb Heartbeat) {
		if hb.MainExited {
			mu.Lock()
			mainExited = true
			mu.Unlock()
		}
	}
	result, err := Run(context.Background(), request)
	if err != nil {
		t.Fatalf("unexpected start error: %v", err)
	}
	if result.CleanupError == nil {
		t.Fatalf("expected post-exit CleanupError, got nil")
	}
	mu.Lock()
	saw := mainExited
	mu.Unlock()
	if !saw {
		t.Fatalf("expected Heartbeat.MainExited=true while descendant held pipes")
	}
	assertPidsGone(t, readPids(t, pidfile))
}
