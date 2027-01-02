package run

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/process"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

func TestCLIEventUnwritablePathDoesNotBlockRun(t *testing.T) {
	runTestParallel(t)
	repo := t.TempDir()
	files := map[string]string{
		"go.mod":     "module example.com/eventfail\n\ngo 1.26\n",
		"ok_test.go": "package eventfail\nimport \"testing\"\nfunc TestOK(t *testing.T) {}\n",
		".dfs.toml":  "[tests]\ncommand = [\"go\", \"test\", \"./...\"]\n\n[tests.impact]\nenabled = true\n",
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
	// Make dfs-cli-events.jsonl a directory so AtomicReplace fails deterministically.
	eventsDir := storage.CLIEventsPath(filepath.Join(repo, ".git"))
	if err := os.MkdirAll(eventsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	res := Run(Options{ExplicitCwd: repo, Version: "5.0.1"})
	if res.ExitCode != 0 {
		t.Fatalf("event write failure altered run verdict: %+v", res)
	}
}

func TestCLIEventOrdinaryTestFailureDoesNotEmit(t *testing.T) {
	runTestParallel(t)
	repo := t.TempDir()
	files := map[string]string{
		"go.mod":       "module example.com/failplain\n\ngo 1.26\n",
		"fail_test.go": "package failplain\nimport \"testing\"\nfunc TestFail(t *testing.T) { t.Fatal(\"boom\") }\n",
		".dfs.toml":    "[tests]\ncommand = [\"go\", \"test\", \"./...\"]\n",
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
	res := Run(Options{ExplicitCwd: repo, Version: "5.0.1"})
	if res.ExitCode != 1 {
		t.Fatalf("expected failing test to exit 1, got %+v", res)
	}
	events := storage.LoadCLIEvents(storage.CLIEventsPath(filepath.Join(repo, ".git")))
	if len(events) != 0 {
		t.Fatalf("ordinary test failure must not emit CLI events, got %+v", events)
	}
}

func TestCLIEventRecordsRedactedDetail(t *testing.T) {
	runTestParallel(t)
	gitDir := t.TempDir()
	secret := "sk-" + strings.Repeat("Q", 30)
	hostPath := "/Users/" + "bob/app"
	recordRunEvent(gitDir, storage.CLIEventImpactFallback, "5.0.1", "fallback in "+hostPath+" token="+secret)
	events := storage.LoadCLIEvents(storage.CLIEventsPath(gitDir))
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1", len(events))
	}
	if strings.Contains(events[0].Detail, secret) || strings.Contains(events[0].Detail, hostPath) {
		t.Fatalf("event detail not redacted: %q", events[0].Detail)
	}
	if events[0].Kind != storage.CLIEventImpactFallback || events[0].Version != "5.0.1" || events[0].Command != "run" {
		t.Fatalf("unexpected event metadata: %+v", events[0])
	}
}

func TestCLIEventHeartbeatStalledThreshold(t *testing.T) {
	runTestParallel(t)
	if HeartbeatStalledThreshold != 60*time.Second {
		t.Fatalf("HeartbeatStalledThreshold = %v, want 60s", HeartbeatStalledThreshold)
	}
	repo := t.TempDir()
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	req := withHeartbeat(process.Request{Dir: repo}, Options{
		Version:    "5.0.1",
		OnProgress: func(ProgressEvent) {},
	}, []string{"go", "test", "./..."})
	if req.OnHeartbeat == nil {
		t.Fatal("expected OnHeartbeat callback")
	}
	eventsPath := storage.CLIEventsPath(filepath.Join(repo, ".git"))
	req.OnHeartbeat(process.Heartbeat{Argv: []string{"go", "test"}, Elapsed: 59 * time.Second, Idle: 59 * time.Second, HasOutput: true, LastOutput: "working"})
	if got := storage.LoadCLIEvents(eventsPath); len(got) != 0 {
		t.Fatalf("59s idle emitted premature heartbeat_stalled: %+v", got)
	}
	req.OnHeartbeat(process.Heartbeat{Argv: []string{"go", "test"}, Elapsed: 60 * time.Second, Idle: 60 * time.Second, HasOutput: true, LastOutput: "working"})
	req.OnHeartbeat(process.Heartbeat{Argv: []string{"go", "test"}, Elapsed: 70 * time.Second, Idle: 70 * time.Second, HasOutput: true, LastOutput: "working"})
	got := storage.LoadCLIEvents(eventsPath)
	if len(got) != 1 || got[0].Kind != storage.CLIEventHeartbeatStalled || got[0].Version != "5.0.1" {
		t.Fatalf("expected single deduplicated heartbeat_stalled event, got %+v", got)
	}
}

func TestCLIEventHeartbeatStalledSkippedWhenMainExitedOrAllPackagesFinished(t *testing.T) {
	runTestParallel(t)
	repo := t.TempDir()
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	var events []ProgressEvent
	req := withHeartbeat(process.Request{Dir: repo}, Options{
		Version: "5.1.0",
		OnProgress: func(ev ProgressEvent) {
			events = append(events, ev)
		},
	}, []string{"go", "test", "-json", "./..."})
	eventsPath := storage.CLIEventsPath(filepath.Join(repo, ".git"))

	// Case 1: MainExited=true must NOT record heartbeat_stalled and must signal PostExit.
	req.OnHeartbeat(process.Heartbeat{Argv: []string{"go", "test"}, Elapsed: 75 * time.Second, Idle: 70 * time.Second, HasOutput: true, LastOutput: "ok pkg 1.0s", MainExited: true})
	if got := storage.LoadCLIEvents(eventsPath); len(got) != 0 {
		t.Fatalf("MainExited must not emit heartbeat_stalled: %+v", got)
	}
	if len(events) != 1 || !events[0].MainExited || events[0].Signal != HeartbeatPostExit {
		t.Fatalf("expected MainExited PostExit event, got %+v", events)
	}

	// Case 2: Idle gap between Go packages (len(running)==0 && donePkgs>0) WITHOUT MainExited
	// must NOT suppress heartbeat_stalled or claim PostExit.
	req.Preview(0, "{\"Action\":\"start\",\"Package\":\"example.com/p\"}\n{\"Action\":\"pass\",\"Package\":\"example.com/p\"}\n")
	req.OnHeartbeat(process.Heartbeat{Argv: []string{"go", "test"}, Elapsed: 90 * time.Second, Idle: 80 * time.Second, HasOutput: true, LastOutput: "ok example.com/p 1.0s"})
	if got := storage.LoadCLIEvents(eventsPath); len(got) != 1 || got[0].Kind != storage.CLIEventHeartbeatStalled {
		t.Fatalf("idle gap without MainExited must still record heartbeat_stalled: %+v", got)
	}
	if len(events) != 2 || events[1].Signal != HeartbeatRoutine || !strings.Contains(events[1].LastOutput, "1 package(s) done") {
		t.Fatalf("expected Routine idle-gap event, got %+v", events)
	}

	// Case 3: Active package with completed count uses counter-first "running (...):" summary.
	req.Preview(0, "{\"Action\":\"start\",\"Package\":\"github.com/ROM4n2/defensive-cli/internal/run\"}\n{\"Action\":\"start\",\"Package\":\"github.com/ROM4n2/defensive-cli/tests/e2e\"}\n")
	req.OnHeartbeat(process.Heartbeat{Argv: []string{"go", "test"}, Elapsed: 100 * time.Second, Idle: 1 * time.Second, HasOutput: true, LastOutput: "=== RUN TestSomething"})
	if len(events) != 3 || events[2].LastOutput != "running (1 done, 2 active): internal/run, tests/e2e" {
		t.Fatalf("expected counter-first compact active package summary, got %+v", events)
	}
}

func TestCLIEventRecordsCleanupIncomplete(t *testing.T) {
	runTestParallel(t)
	repo := t.TempDir()
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	eventsPath := storage.CLIEventsPath(filepath.Join(repo, ".git"))
	recordCleanupIncomplete(repo, "5.0.1", nil)
	if got := storage.LoadCLIEvents(eventsPath); len(got) != 0 {
		t.Fatalf("nil error must not emit event, got %+v", got)
	}
	recordCleanupIncomplete(repo, "5.0.1", errors.New("kill tree failed in "+"/Users/"+"bob/app"))
	got := storage.LoadCLIEvents(eventsPath)
	if len(got) != 1 || got[0].Kind != storage.CLIEventCleanupIncomplete {
		t.Fatalf("expected cleanup_incomplete event, got %+v", got)
	}
	if strings.Contains(got[0].Detail, "/Users/"+"bob/app") {
		t.Fatalf("cleanup_incomplete leaked host path: %q", got[0].Detail)
	}
}

func TestCLIEventRecordsConfigMismatchAndCorruptState(t *testing.T) {
	runTestParallel(t)
	repo := t.TempDir()
	files := map[string]string{
		"go.mod":    "module example.com/mismatch\n\ngo 1.26\n",
		".dfs.toml": "[tests]\nunknown_future_key = true\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	res := Run(Options{ExplicitCwd: repo, Version: "5.0.1"})
	if res.ExitCode != 1 || !res.ConfigUnknownKey {
		t.Fatalf("expected unknown key block, got %+v", res)
	}
	events := storage.LoadCLIEvents(storage.CLIEventsPath(filepath.Join(repo, ".git")))
	if len(events) != 1 || events[0].Kind != storage.CLIEventConfigVersionMismatch {
		t.Fatalf("expected config_version_mismatch event, got %+v", events)
	}

	// Corrupt baseline file should emit corrupt_state_discarded when probed.
	gd := filepath.Join(repo, ".git")
	if err := os.WriteFile(storage.UnitCachePath(gd), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = loadUnitCacheStateWithTelemetry(gd, "5.0.1")
	events = storage.LoadCLIEvents(storage.CLIEventsPath(gd))
	found := false
	for _, ev := range events {
		if ev.Kind == storage.CLIEventCorruptStateDiscarded {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected corrupt_state_discarded event, got %+v", events)
	}
}
