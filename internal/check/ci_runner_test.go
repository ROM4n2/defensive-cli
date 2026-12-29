package check

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunCIStepsRealOverlapWithSyncBarrier(t *testing.T) {
	started0 := make(chan struct{})
	started1 := make(chan struct{})
	bothEntered := func(ch <-chan struct{}) error {
		select {
		case <-ch:
			return nil
		case <-time.After(3 * time.Second):
			return errors.New("peer step did not overlap within sync barrier")
		}
	}

	steps := []ciStep{
		{Name: "s0", Run: func() ([]Event, bool) {
			close(started0)
			if err := bothEntered(started1); err != nil {
				return []Event{{Kind: EventBlock, Text: err.Error()}}, true
			}
			return []Event{{Kind: EventPass, Text: "s0 overlapped"}}, false
		}},
		{Name: "s1", Run: func() ([]Event, bool) {
			close(started1)
			if err := bothEntered(started0); err != nil {
				return []Event{{Kind: EventBlock, Text: err.Error()}}, true
			}
			return []Event{{Kind: EventPass, Text: "s1 overlapped"}}, false
		}},
	}

	events, failed := runCISteps(context.Background(), steps, 2)
	if len(failed) != 0 {
		t.Fatalf("barrier steps failed (no real overlap?): failed=%v events=%+v", failed, events)
	}
	if len(events) != 2 || events[0].Text != "s0 overlapped" || events[1].Text != "s1 overlapped" {
		t.Fatalf("expected ordered overlap events, got %+v", events)
	}
}

func TestRunCIStepsSerialVsParallelBitIdentical(t *testing.T) {
	cases := map[string]map[int]string{
		"zero-failures": {},
		"one-failure":   {2: "fail"},
		"multi-failure": {0: "fail", 2: "fail", 3: "fail"},
		"multi-panic":   {0: "panic", 1: "fail", 3: "panic"},
	}
	// Fixed staggered delays invert completion order vs serial index order.
	delays := []time.Duration{40 * time.Millisecond, 5 * time.Millisecond, 20 * time.Millisecond, 1 * time.Millisecond}
	names := []string{"hygiene", "structure", "map-status", "leak"}

	for label, behavior := range cases {
		t.Run(label, func(t *testing.T) {
			build := func() []ciStep {
				steps := make([]ciStep, 4)
				for i := 0; i < 4; i++ {
					i := i
					steps[i] = ciStep{
						Name: names[i],
						Run: func() ([]Event, bool) {
							time.Sleep(delays[i])
							mode := behavior[i]
							switch mode {
							case "panic":
								panic(fmt.Sprintf("boom-%d", i))
							case "fail":
								return []Event{
									{Kind: EventFinding, Text: fmt.Sprintf("finding-%d-a", i)},
									{Kind: EventFail, Text: "step: " + names[i]},
								}, true
							default:
								return []Event{{Kind: EventPass, Text: "pass " + names[i]}}, false
							}
						},
					}
				}
				return steps
			}

			serialEvents, serialFailed := runCISteps(context.Background(), build(), 1)
			parEvents, parFailed := runCISteps(context.Background(), build(), 2)

			b1, err1 := json.Marshal(serialEvents)
			b2, err2 := json.Marshal(parEvents)
			if err1 != nil || err2 != nil {
				t.Fatal(err1, err2)
			}
			if !bytes.Equal(b1, b2) {
				t.Fatalf("events bytes differ:\nserial=%s\nparallel=%s", b1, b2)
			}
			if !reflect.DeepEqual(serialFailed, parFailed) {
				t.Fatalf("failedNames order differ: serial=%v parallel=%v", serialFailed, parFailed)
			}
		})
	}
}

func TestRunCIStepsConcurrencyCapAndOrder(t *testing.T) {
	var active atomic.Int32
	var maxSeen atomic.Int32
	var ran atomic.Int32

	var steps []ciStep
	for i := 0; i < 4; i++ {
		i := i
		steps = append(steps, ciStep{
			Name: fmt.Sprintf("step-%d", i),
			Run: func() ([]Event, bool) {
				cur := active.Add(1)
				for {
					observed := maxSeen.Load()
					if cur <= observed || maxSeen.CompareAndSwap(observed, cur) {
						break
					}
				}
				ran.Add(1)
				time.Sleep(25 * time.Millisecond)
				active.Add(-1)
				return []Event{{Kind: EventPass, Text: fmt.Sprintf("done-%d", i)}}, false
			},
		})
	}

	events, failed := runCISteps(context.Background(), steps, 2)
	if len(failed) != 0 {
		t.Fatalf("unexpected failed steps: %v", failed)
	}
	if got := maxSeen.Load(); got != 2 {
		t.Fatalf("expected peak in-flight concurrency exactly 2, got %d", got)
	}
	if ran.Load() != 4 {
		t.Fatalf("expected all 4 steps to run, got %d", ran.Load())
	}
	for i, ev := range events {
		want := fmt.Sprintf("done-%d", i)
		if ev.Text != want {
			t.Fatalf("slot order violated at %d: got %q want %q", i, ev.Text, want)
		}
	}
}

func TestRunCIStepsCancellationStopsDispatchAndFailsClosed(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	ranCounts := make([]int, 4)
	steps := make([]ciStep, 4)
	for i := 0; i < 4; i++ {
		i := i
		steps[i] = ciStep{
			Name: fmt.Sprintf("s%d", i),
			Run: func() ([]Event, bool) {
				mu.Lock()
				ranCounts[i]++
				mu.Unlock()
				if i == 0 {
					cancel()
				}
				return []Event{{Kind: EventPass, Text: fmt.Sprintf("ok-%d", i)}}, false
			},
		}
	}

	events, failed := runCISteps(ctx, steps, 1)
	mu.Lock()
	defer mu.Unlock()
	if ranCounts[0] != 1 || ranCounts[1] != 0 || ranCounts[2] != 0 || ranCounts[3] != 0 {
		t.Fatalf("queued steps dispatched after cancel: ranCounts=%v", ranCounts)
	}
	if len(failed) != 3 || failed[0] != "s1" || failed[1] != "s2" || failed[2] != "s3" {
		t.Fatalf("unexecuted steps must fail closed in order, got failedNames=%v", failed)
	}
	// Verify event order: s0's pass event first, then cancellation failures for s1..s3.
	if len(events) == 0 || events[0].Text != "ok-0" {
		t.Fatalf("unexpected ordered events on cancel: %+v", events)
	}
}

func ciTestRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	runGit := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q", "-b", "main")
	runGit("config", "user.name", "CI Test")
	runGit("config", "user.email", "ci@example.invalid")
	runGit("config", "commit.gpgsign", "false")
	runGit("config", "core.autocrlf", "false")
	writeAndCommit := func(rel, body, msg string) {
		if err := os.WriteFile(filepath.Join(repo, rel), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit("add", "-A")
		runGit("commit", "-q", "-m", msg)
	}
	writeAndCommit("clean.py", "x = 1\n", "init clean")
	writeAndCommit("creds.txt", "TOKEN = 'sk-"+"AAAAAAAAAAAAAAAAAAAAAAAAAAAA"+"'\n", "add tracked leak")
	return repo
}

func TestCIJobs1AndJobs2IdenticalOnRealRepos(t *testing.T) {
	// Tracked secret makes the leak step fail alongside passing steps.
	repo := ciTestRepo(t)

	serial := ciRun(context.Background(), Options{ExplicitCwd: repo}, 1)
	parallel := ciRun(context.Background(), Options{ExplicitCwd: repo}, 2)
	b1, _ := json.Marshal(serial)
	b2, _ := json.Marshal(parallel)
	if !bytes.Equal(b1, b2) {
		t.Fatalf("CI jobs=1 vs jobs=2 Result mismatch:\nserial=%s\nparallel=%s", b1, b2)
	}

	viaPublic := CI(Options{ExplicitCwd: repo})
	b3, _ := json.Marshal(viaPublic)
	if !bytes.Equal(b2, b3) {
		t.Fatalf("public CI() does not match parallel jobs=2 result:\njobs2=%s\nCI()=%s", b2, b3)
	}
}

func TestCIFullOmitsNoPythonStructureSkip(t *testing.T) {
	repo := initCheckRepo(t, "")
	writeRepoFile(t, repo, "go.mod", "module example.com/purego\n")
	writeRepoFile(t, repo, "main.go", "package main\nfunc main() {}\n")
	w1CheckGit(t, repo, "add", ".")
	w1CheckGit(t, repo, "commit", "-qm", "pure go repo")

	full := CI(Options{ExplicitCwd: repo})
	if full.ExitCode != 0 {
		t.Fatalf("expected full CI clean: %+v", full)
	}
	for _, ev := range full.Events {
		if ev.Kind == EventSkip && ev.Text == "structure: no Python modules found; native project tools must take over." {
			t.Fatalf("full CI should omit irrelevant Python skip: %+v", full.Events)
		}
	}

	only := CI(Options{ExplicitCwd: repo, Only: "structure"})
	if only.ExitCode != 0 {
		t.Fatalf("expected --only structure clean: %+v", only)
	}
	foundSkip := false
	for _, ev := range only.Events {
		if ev.Kind == EventSkip && ev.Text == "structure: no Python modules found; native project tools must take over." {
			foundSkip = true
		}
	}
	if !foundSkip {
		t.Fatalf("explicit --only structure must keep [SKIP] line: %+v", only.Events)
	}
}
