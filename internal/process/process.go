// Package process spawns user test engines with argv arrays, non-interactive stdin,
// root cwd, env overrides, continuous dual-stream draining, timeout/cancellation and
// bounded process-tree reclamation.
package process

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

const cleanupTimeout = 2 * time.Second

type Outcome int

const (
	OutcomeCompleted Outcome = iota
	OutcomeTimedOut
	OutcomeCanceled
)

func (o Outcome) String() string {
	switch o {
	case OutcomeCompleted:
		return "completed"
	case OutcomeTimedOut:
		return "timed_out"
	case OutcomeCanceled:
		return "canceled"
	default:
		return "unknown"
	}
}

type Request struct {
	Argv            []string
	Dir             string
	Env             []string
	Timeout           time.Duration
	PostExitWaitDelay time.Duration // Optional grace after main process exits before reclaiming open pipes.
	Heartbeat         time.Duration
	OnHeartbeat       func(Heartbeat)
	MaxCaptureBytes   int // Optional per-stream bound; overflow marks the result truncated.

	// Preview receives ordered per-stream chunks under the tracker lock.
	// Raw capture for the result is independent of preview transformation.
	Preview func(stream int, chunk string) string
}

// Heartbeat is a periodic liveness snapshot while a child is still running.
type Heartbeat struct {
	Argv       []string
	Elapsed    time.Duration
	LastOutput string
	Idle       time.Duration
	HasOutput  bool
	MainExited bool
}

type Result struct {
	Argv             []string
	ExitCode         int
	Stdout           string
	Stderr           string
	Outcome          Outcome
	CleanupError     error
	CaptureTruncated bool
}

// StartError distinguishes "engine could not be started" from "engine ran and failed".
type StartError struct {
	Argv0    string
	Err      error
	NotFound bool
}

func (e *StartError) Error() string {
	return e.Err.Error()
}

func (e *StartError) Unwrap() error {
	return e.Err
}

type lockedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	if b.limit > 0 && len(p) > b.limit-b.buf.Len() {
		b.truncated = true
		p = p[:b.limit-b.buf.Len()]
	}
	_, err := b.buf.Write(p)
	return n, err
}

func (b *lockedBuffer) Truncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.truncated
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type outputTracker struct {
	mu       sync.Mutex
	lastLine string
	partial  string
	lastAt   time.Time
	preview  func(int, string) string
}

func (t *outputTracker) record(stream int, text string) {
	if text == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lastAt = time.Now()
	if t.preview != nil {
		t.lastLine = strings.Join(strings.Fields(t.preview(stream, text)), " ")
		return
	}
	t.partial += text
	for {
		index := strings.IndexAny(t.partial, "\r\n")
		if index < 0 {
			break
		}
		line := t.partial[:index]
		rest := t.partial[index+1:]
		if t.partial[index] == '\r' && strings.HasPrefix(rest, "\n") {
			rest = rest[1:]
		}
		t.partial = rest
		if collapsed := strings.Join(strings.Fields(line), " "); collapsed != "" {
			t.lastLine = collapsed
		}
	}
}

func (t *outputTracker) snapshot(now time.Time) (string, time.Duration, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	current := strings.Join(strings.Fields(t.partial), " ")
	if current == "" {
		current = t.lastLine
	}
	if t.lastAt.IsZero() {
		return current, 0, false
	}
	return current, now.Sub(t.lastAt), true
}

func outcomeForContext(parent, run context.Context) Outcome {
	if parent != nil && parent.Err() != nil && !errors.Is(parent.Err(), context.DeadlineExceeded) {
		return OutcomeCanceled
	}
	if errors.Is(run.Err(), context.DeadlineExceeded) {
		return OutcomeTimedOut
	}
	return OutcomeCanceled
}

func exitCodeOf(cmd *exec.Cmd, exited bool) int {
	if exited && cmd.ProcessState != nil {
		return cmd.ProcessState.ExitCode()
	}
	return 1
}

// Run starts argv with non-interactive stdin, drains stdout/stderr concurrently and
// returns a typed outcome. Error is reserved for startup failures (*StartError); timeout,
// cancellation and cleanup failures are reported on Result.
func Run(ctx context.Context, request Request) (Result, error) {
	argv := append([]string(nil), request.Argv...)
	if len(argv) == 0 {
		return Result{}, &StartError{Argv0: "", Err: errors.New("empty argv")}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx := ctx
	if request.Timeout > 0 {
		var cancelTimeout context.CancelFunc
		runCtx, cancelTimeout = context.WithTimeout(ctx, request.Timeout)
		defer cancelTimeout()
	}
	if runCtx.Err() != nil {
		return Result{
			Argv: argv, ExitCode: 1, Outcome: outcomeForContext(ctx, runCtx),
		}, nil
	}

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = request.Dir
	if request.Env != nil {
		cmd.Env = request.Env
	}
	cmd.Stdin = nil
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		return Result{Argv: argv, ExitCode: 1}, &StartError{Argv0: argv[0], Err: err}
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		stdoutR.Close()
		stdoutW.Close()
		return Result{Argv: argv, ExitCode: 1}, &StartError{Argv0: argv[0], Err: err}
	}
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW
	configureStart(cmd)
	if err := cmd.Start(); err != nil {
		stdoutR.Close()
		stdoutW.Close()
		stderrR.Close()
		stderrW.Close()
		notFound := errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOENT)
		return Result{Argv: argv, ExitCode: 1}, &StartError{Argv0: argv[0], Err: err, NotFound: notFound}
	}
	stdoutW.Close()
	stderrW.Close()

	tree, attachErr := attachTree(cmd)
	if attachErr != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		stdoutR.Close()
		stderrR.Close()
		return Result{Argv: argv, ExitCode: 1}, &StartError{Argv0: argv[0], Err: attachErr}
	}

	stdout := &lockedBuffer{limit: request.MaxCaptureBytes}
	stderr := &lockedBuffer{limit: request.MaxCaptureBytes}
	tracker := &outputTracker{preview: request.Preview}
	drain := func(reader *os.File, sink *lockedBuffer, stream int) {
		buffer := make([]byte, 32*1024)
		for {
			count, readErr := reader.Read(buffer)
			if count > 0 {
				_, _ = sink.Write(buffer[:count])
				if request.Heartbeat > 0 && request.OnHeartbeat != nil && request.MaxCaptureBytes == 0 {
					tracker.record(stream, string(buffer[:count]))
				}
			}
			if readErr != nil {
				return
			}
		}
	}
	var readers sync.WaitGroup
	readers.Add(2)
	go func() {
		defer readers.Done()
		defer stdoutR.Close()
		drain(stdoutR, stdout, 0)
	}()
	go func() {
		defer readers.Done()
		defer stderrR.Close()
		drain(stderrR, stderr, 1)
	}()
	readersDone := make(chan struct{})
	go func() {
		readers.Wait()
		close(readersDone)
	}()

	mainDone := make(chan error, 1)
	go func() {
		mainDone <- cmd.Wait()
	}()
	started := time.Now()
	var ticks <-chan time.Time
	if request.Heartbeat > 0 && request.OnHeartbeat != nil {
		ticker := time.NewTicker(request.Heartbeat)
		defer ticker.Stop()
		ticks = ticker.C
	}
	mainExited := false
	var postExitTimer *time.Timer
	var postExitC <-chan time.Time
	defer func() {
		if postExitTimer != nil {
			postExitTimer.Stop()
		}
	}()
	for mainDone != nil || readersDone != nil {
		select {
		case <-mainDone:
			mainDone = nil
			mainExited = true
			if readersDone != nil && request.PostExitWaitDelay > 0 {
				postExitTimer = time.NewTimer(request.PostExitWaitDelay)
				postExitC = postExitTimer.C
			}
		case <-readersDone:
			readersDone = nil
			if postExitTimer != nil {
				postExitTimer.Stop()
				postExitC = nil
			}
		case <-postExitC:
			return finishPostExitTimeout(
				tree, cmd, readersDone, stdoutR, stderrR, stdout, stderr, argv,
			)
		case now := <-ticks:
			lastOutput, idle, hasOutput := tracker.snapshot(now)
			request.OnHeartbeat(Heartbeat{
				Argv: append([]string(nil), argv...), Elapsed: time.Since(started),
				LastOutput: lastOutput, Idle: idle, HasOutput: hasOutput, MainExited: mainExited,
			})
		case <-runCtx.Done():
			return finishInterrupted(
				runCtx, ctx, tree, cmd, mainDone, mainExited, readersDone,
				stdoutR, stderrR, stdout, stderr, argv,
			)
		}
	}

	cleanupCtx, cancelCleanup := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancelCleanup()
	tree.terminate()
	cleanupErr := tree.waitGone(cleanupCtx)
	tree.close()
	return Result{
		Argv:             argv,
		ExitCode:         exitCodeOf(cmd, mainExited),
		Stdout:           stdout.String(),
		Stderr:           stderr.String(),
		CaptureTruncated: stdout.Truncated() || stderr.Truncated(),
		Outcome:          OutcomeCompleted,
		CleanupError:     cleanupErr,
	}, nil
}

func finishInterrupted(
	runCtx, parent context.Context,
	tree *treeController,
	cmd *exec.Cmd,
	mainDone <-chan error,
	mainExited bool,
	readersDone <-chan struct{},
	stdoutR, stderrR *os.File,
	stdout, stderr *lockedBuffer,
	argv []string,
) (Result, error) {
	outcome := outcomeForContext(parent, runCtx)
	cleanupCtx, cancelCleanup := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancelCleanup()
	tree.terminate()

	var cleanupErr error
	if !mainExited && mainDone != nil {
		select {
		case <-mainDone:
			mainExited = true
		case <-cleanupCtx.Done():
			cleanupErr = errors.New("timed out waiting for test engine exit after termination")
		}
	}
	if treeErr := tree.waitGone(cleanupCtx); treeErr != nil && cleanupErr == nil {
		cleanupErr = treeErr
	}
	if readersDone != nil {
		select {
		case <-readersDone:
		case <-cleanupCtx.Done():
			_ = stdoutR.Close()
			_ = stderrR.Close()
			if cleanupErr == nil {
				cleanupErr = errors.New("output streams stayed open after process tree termination")
			}
			select {
			case <-readersDone:
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	tree.close()
	return Result{
		Argv:             argv,
		ExitCode:         exitCodeOf(cmd, mainExited),
		Stdout:           stdout.String(),
		Stderr:           stderr.String(),
		CaptureTruncated: stdout.Truncated() || stderr.Truncated(),
		Outcome:          outcome,
		CleanupError:     cleanupErr,
	}, nil
}
