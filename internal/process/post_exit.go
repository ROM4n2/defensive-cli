package process

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"time"
)

// finishPostExitTimeout reclaims a process tree whose main process already
// exited while descendant processes kept stdout/stderr pipes open past
// Request.PostExitWaitDelay. Always uses a detached cleanup context so a
// canceled caller context never skips teardown.
func finishPostExitTimeout(
	tree *treeController,
	cmd *exec.Cmd,
	readersDone <-chan struct{},
	stdoutR, stderrR *os.File,
	stdout, stderr *lockedBuffer,
	argv []string,
) (Result, error) {
	cleanupCtx, cancelCleanup := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancelCleanup()
	tree.terminate()

	treeErr := tree.waitGone(cleanupCtx)
	if readersDone != nil {
		select {
		case <-readersDone:
		case <-cleanupCtx.Done():
			_ = stdoutR.Close()
			_ = stderrR.Close()
			select {
			case <-readersDone:
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	tree.close()

	cleanupErr := errors.New("output streams stayed open after main process exited")
	if treeErr != nil {
		cleanupErr = errors.New(cleanupErr.Error() + "; " + treeErr.Error())
	}
	return Result{
		Argv:             argv,
		ExitCode:         exitCodeOf(cmd, true),
		Stdout:           stdout.String(),
		Stderr:           stderr.String(),
		CaptureTruncated: stdout.Truncated() || stderr.Truncated(),
		Outcome:          OutcomeCompleted,
		CleanupError:     cleanupErr,
	}, nil
}
