package process

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	helperModeEnv   = "DFS_PROCESS_HELPER"
	helperPidfile   = "DFS_PROCESS_PIDFILE"
	helperCounter   = "DFS_PROCESS_COUNTER"
	helperTreeExit  = "DFS_PROCESS_TREE_EXIT"
	largeStreamSize = 1 << 20
)

func setEnvValue(env []string, key, value string) []string {
	prefix := key + "="
	result := make([]string, 0, len(env)+1)
	for _, item := range env {
		if !strings.HasPrefix(item, prefix) {
			result = append(result, item)
		}
	}
	return append(result, prefix+value)
}

func helperArgv(extra ...string) []string {
	argv := []string{os.Args[0], "-test.run=TestHelperProcess$"}
	return append(argv, extra...)
}

func helperArgs() []string {
	for index, arg := range os.Args {
		if strings.HasPrefix(arg, "-test.run=") {
			return append([]string(nil), os.Args[index+1:]...)
		}
	}
	return append([]string(nil), os.Args[1:]...)
}

func appendLine(path, line string) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	_, writeErr := fmt.Fprintln(file, line)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func writeAll(file *os.File, data []byte) {
	for len(data) > 0 {
		written, err := file.Write(data)
		if err != nil {
			os.Exit(3)
		}
		data = data[written:]
	}
}

func treeRootHelper() {
	if counter := os.Getenv(helperCounter); counter != "" {
		if err := appendLine(counter, "start"); err != nil {
			fmt.Fprintf(os.Stderr, "counter: %v", err)
			os.Exit(3)
		}
	}
	child := exec.Command(os.Args[0], "-test.run=TestHelperProcess$")
	child.Env = setEnvValue(os.Environ(), helperModeEnv, "tree-child")
	child.Stdout = os.Stdout
	child.Stderr = os.Stderr
	if err := child.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "spawn descendant: %v", err)
		os.Exit(3)
	}
	pidfile := os.Getenv(helperPidfile)
	if err := appendLine(pidfile, strconv.Itoa(os.Getpid())); err != nil {
		fmt.Fprintf(os.Stderr, "pidfile: %v", err)
		os.Exit(3)
	}
	if err := appendLine(pidfile, strconv.Itoa(child.Process.Pid)); err != nil {
		fmt.Fprintf(os.Stderr, "pidfile: %v", err)
		os.Exit(3)
	}
	if os.Getenv(helperTreeExit) == "1" {
		os.Exit(0)
	}
	time.Sleep(60 * time.Second)
	os.Exit(0)
}

func TestHelperProcess(t *testing.T) {
	mode := os.Getenv(helperModeEnv)
	if mode == "" {
		return
	}
	switch mode {
	case "streams":
		fmt.Fprint(os.Stdout, "stdout-line")
		fmt.Fprint(os.Stderr, "stderr-line")
		os.Exit(7)
	case "stdin":
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			fmt.Fprintf(os.Stderr, "stdin error: %v", err)
			os.Exit(3)
		}
		fmt.Fprintf(os.Stdout, "stdin=%d", len(data))
		os.Exit(0)
	case "cwd-argv":
		cwd, err := os.Getwd()
		if err != nil {
			fmt.Fprintf(os.Stderr, "cwd error: %v", err)
			os.Exit(3)
		}
		payload, err := json.Marshal(struct {
			Cwd  string   `json:"cwd"`
			Args []string `json:"args"`
		}{Cwd: cwd, Args: helperArgs()})
		if err != nil {
			fmt.Fprintf(os.Stderr, "marshal error: %v", err)
			os.Exit(3)
		}
		writeAll(os.Stdout, payload)
		os.Exit(0)
	case "large":
		var wait sync.WaitGroup
		wait.Add(2)
		go func() {
			defer wait.Done()
			writeAll(os.Stdout, append(bytes.Repeat([]byte("O"), largeStreamSize), []byte("OUT-END")...))
		}()
		go func() {
			defer wait.Done()
			writeAll(os.Stderr, append(bytes.Repeat([]byte("E"), largeStreamSize), []byte("ERR-END")...))
		}()
		wait.Wait()
		os.Exit(0)
	case "tree-root":
		treeRootHelper()
	case "tree-child":
		time.Sleep(60 * time.Second)
		os.Exit(0)
	case "counter":
		counter := os.Getenv(helperCounter)
		if err := appendLine(counter, "start"); err != nil {
			fmt.Fprintf(os.Stderr, "counter: %v", err)
			os.Exit(3)
		}
		time.Sleep(60 * time.Second)
		os.Exit(0)
	default:
		fmt.Fprintf(os.Stderr, "unknown helper mode %q", mode)
		os.Exit(2)
	}
}

func helperRequest(mode string, extraEnv ...string) Request {
	env := setEnvValue(os.Environ(), helperModeEnv, mode)
	for index := 0; index+1 < len(extraEnv); index += 2 {
		env = setEnvValue(env, extraEnv[index], extraEnv[index+1])
	}
	return Request{Argv: helperArgv(), Env: env}
}

func resolvePath(t *testing.T, value string) string {
	t.Helper()
	if resolved, err := filepath.EvalSymlinks(value); err == nil {
		value = resolved
	}
	absolute, err := filepath.Abs(value)
	if err != nil {
		t.Fatalf("abs(%q): %v", value, err)
	}
	return filepath.Clean(absolute)
}

func readPids(t *testing.T, path string) []int {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read pidfile: %v", err)
	}
	fields := strings.Fields(string(body))
	pids := make([]int, 0, len(fields))
	for _, field := range fields {
		pid, parseErr := strconv.Atoi(field)
		if parseErr == nil && pid > 0 {
			pids = append(pids, pid)
		}
	}
	if len(pids) < 2 {
		t.Fatalf("expected parent and descendant pids, got %v (raw %q)", pids, string(body))
	}
	return pids
}

func assertPidsGone(t *testing.T, pids []int) {
	t.Helper()
	for _, pid := range pids {
		if !waitProcessGone(pid, 3*time.Second) {
			t.Fatalf("process %d is still alive after process tree cleanup", pid)
		}
	}
}

func TestRunCapturesDualStreamsAndExitCode(t *testing.T) {
	request := helperRequest("streams")
	request.Dir = t.TempDir()
	result, err := Run(context.Background(), request)
	if err != nil {
		t.Fatalf("unexpected start error: %v", err)
	}
	if result.Outcome != OutcomeCompleted {
		t.Fatalf("Outcome = %v, want completed", result.Outcome)
	}
	if result.ExitCode != 7 {
		t.Fatalf("ExitCode = %d, want 7", result.ExitCode)
	}
	if result.Stdout != "stdout-line" || result.Stderr != "stderr-line" {
		t.Fatalf("streams mismatch: stdout=%q stderr=%q", result.Stdout, result.Stderr)
	}
	if result.CleanupError != nil {
		t.Fatalf("unexpected cleanup error: %v", result.CleanupError)
	}
	if !reflect.DeepEqual(result.Argv, request.Argv) {
		t.Fatalf("Argv = %v, want %v", result.Argv, request.Argv)
	}
}

func TestRunClassifiesStartErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing-engine-binary")
	_, err := Run(context.Background(), Request{Argv: []string{missing}, Dir: t.TempDir()})
	var startErr *StartError
	if !errors.As(err, &startErr) {
		t.Fatalf("expected StartError, got %v", err)
	}
	if !startErr.NotFound {
		t.Fatalf("missing executable path must be classified NotFound: %+v", startErr)
	}
	_, err = Run(context.Background(), Request{Argv: []string{"definitely-not-real-engine-xyz"}, Dir: t.TempDir()})
	if !errors.As(err, &startErr) || !startErr.NotFound {
		t.Fatalf("missing PATH engine must be classified NotFound: %v", err)
	}
}

func TestRunTimeoutReapsDescendantHoldingPipes(t *testing.T) {
	pidfile := filepath.Join(t.TempDir(), "pids.txt")
	request := helperRequest("tree-root", helperPidfile, pidfile)
	request.Dir = t.TempDir()
	md := newManualDeadline()
	defer md.Expire()
	fallback := time.AfterFunc(5*time.Second, md.Expire)
	defer fallback.Stop()
	md.expireWhen(4*time.Second, func() bool {
		body, err := os.ReadFile(pidfile)
		return err == nil && len(strings.Fields(string(body))) >= 2
	})
	started := time.Now()
	result, err := Run(md, request)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("unexpected start error: %v", err)
	}
	if result.Outcome != OutcomeTimedOut {
		t.Fatalf("Outcome = %v, want timed_out (stdout=%q stderr=%q)", result.Outcome, result.Stdout, result.Stderr)
	}
	if result.CleanupError != nil {
		t.Fatalf("unexpected cleanup error: %v", result.CleanupError)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("timeout path took %s, want bounded return", elapsed)
	}
	assertPidsGone(t, readPids(t, pidfile))
}

func TestRunTimeoutWhenDescendantOutlivesExitedParent(t *testing.T) {
	pidfile := filepath.Join(t.TempDir(), "pids.txt")
	request := helperRequest("tree-root", helperPidfile, pidfile, helperTreeExit, "1")
	request.Dir = t.TempDir()
	md := newManualDeadline()
	defer md.Expire()
	fallback := time.AfterFunc(5*time.Second, md.Expire)
	defer fallback.Stop()
	md.expireWhen(4*time.Second, func() bool {
		body, err := os.ReadFile(pidfile)
		return err == nil && len(strings.Fields(string(body))) >= 2
	})
	started := time.Now()
	result, err := Run(md, request)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("unexpected start error: %v", err)
	}
	if result.Outcome != OutcomeTimedOut {
		t.Fatalf("Outcome = %v, want timed_out when descendant keeps pipes open", result.Outcome)
	}
	if result.CleanupError != nil {
		t.Fatalf("unexpected cleanup error: %v", result.CleanupError)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("timeout path took %s, want bounded return", elapsed)
	}
	assertPidsGone(t, readPids(t, pidfile))
}

func TestRunCancelReapsTreeAndDoesNotRerun(t *testing.T) {
	dir := t.TempDir()
	pidfile := filepath.Join(dir, "pids.txt")
	counter := filepath.Join(dir, "counter.txt")
	request := helperRequest(
		"tree-root",
		helperPidfile, pidfile,
		helperCounter, counter,
	)
	request.Dir = dir
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fallback := time.AfterFunc(5*time.Second, cancel)
	defer fallback.Stop()
	go func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			body, err := os.ReadFile(pidfile)
			if err == nil && len(strings.Fields(string(body))) >= 2 {
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	started := time.Now()
	result, err := Run(ctx, request)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("unexpected start error: %v", err)
	}
	if result.Outcome != OutcomeCanceled {
		t.Fatalf("Outcome = %v, want canceled", result.Outcome)
	}
	if result.CleanupError != nil {
		t.Fatalf("unexpected cleanup error: %v", result.CleanupError)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("cancel path took %s, want bounded return", elapsed)
	}
	assertPidsGone(t, readPids(t, pidfile))
	body, readErr := os.ReadFile(counter)
	if readErr != nil {
		t.Fatalf("counter missing: %v", readErr)
	}
	if lines := strings.Fields(string(body)); len(lines) != 1 || lines[0] != "start" {
		t.Fatalf("command must run exactly once, counter=%q", string(body))
	}
}

func TestRunAlreadyCanceledDoesNotStart(t *testing.T) {
	dir := t.TempDir()
	counter := filepath.Join(dir, "counter.txt")
	request := helperRequest("counter", helperCounter, counter)
	request.Dir = dir
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result, err := Run(ctx, request)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Outcome != OutcomeCanceled {
		t.Fatalf("Outcome = %v, want canceled", result.Outcome)
	}
	if result.CleanupError != nil {
		t.Fatalf("unexpected cleanup error: %v", result.CleanupError)
	}
	if _, statErr := os.Stat(counter); !os.IsNotExist(statErr) {
		t.Fatalf("canceled run must not start the process, counter stat err=%v", statErr)
	}
}

func TestRunDrainsLargeDualStreamsWithoutTruncation(t *testing.T) {
	request := helperRequest("large")
	request.Dir = t.TempDir()
	request.Timeout = 10 * time.Second
	result, err := Run(context.Background(), request)
	if err != nil {
		t.Fatalf("unexpected start error: %v", err)
	}
	if result.Outcome != OutcomeCompleted || result.ExitCode != 0 {
		t.Fatalf("Outcome = %v ExitCode = %d, want completed/0 (cleanup=%v)", result.Outcome, result.ExitCode, result.CleanupError)
	}
	wantStdout := strings.Repeat("O", largeStreamSize) + "OUT-END"
	wantStderr := strings.Repeat("E", largeStreamSize) + "ERR-END"
	if result.Stdout != wantStdout {
		t.Fatalf("stdout was truncated or reordered: len=%d want=%d", len(result.Stdout), len(wantStdout))
	}
	if result.Stderr != wantStderr {
		t.Fatalf("stderr was truncated or reordered: len=%d want=%d", len(result.Stderr), len(wantStderr))
	}
}

func TestRunStdinIsNonInteractive(t *testing.T) {
	request := helperRequest("stdin")
	request.Dir = t.TempDir()
	request.Timeout = 5 * time.Second
	result, err := Run(context.Background(), request)
	if err != nil {
		t.Fatalf("unexpected start error: %v", err)
	}
	if result.Outcome != OutcomeCompleted || result.ExitCode != 0 {
		t.Fatalf("Outcome = %v ExitCode = %d, want completed/0", result.Outcome, result.ExitCode)
	}
	if result.Stdout != "stdin=0" {
		t.Fatalf("child read from interactive stdin: stdout=%q stderr=%q", result.Stdout, result.Stderr)
	}
}

func TestRunPassesCwdAndArgvVerbatim(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "目录 with spaces")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	extra := []string{"arg with spaces", "中文参数", `quote"and\slash`}
	request := Request{
		Argv: helperArgv(extra...),
		Dir:  dir,
		Env:  setEnvValue(os.Environ(), helperModeEnv, "cwd-argv"),
	}
	request.Timeout = 5 * time.Second
	result, err := Run(context.Background(), request)
	if err != nil {
		t.Fatalf("unexpected start error: %v", err)
	}
	if result.Outcome != OutcomeCompleted || result.ExitCode != 0 {
		t.Fatalf("Outcome = %v ExitCode = %d stderr=%q", result.Outcome, result.ExitCode, result.Stderr)
	}
	var payload struct {
		Cwd  string   `json:"cwd"`
		Args []string `json:"args"`
	}
	if decodeErr := json.Unmarshal([]byte(result.Stdout), &payload); decodeErr != nil {
		t.Fatalf("decode payload %q: %v", result.Stdout, decodeErr)
	}
	wantCwd := resolvePath(t, dir)
	gotCwd := resolvePath(t, payload.Cwd)
	if gotCwd != wantCwd && !strings.EqualFold(gotCwd, wantCwd) {
		t.Fatalf("cwd = %q, want %q", gotCwd, wantCwd)
	}
	if !reflect.DeepEqual(payload.Args, extra) {
		t.Fatalf("args = %v, want %v", payload.Args, extra)
	}
}
