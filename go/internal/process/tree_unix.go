//go:build !windows

package process

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"time"
)

func configureStart(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func attachTree(cmd *exec.Cmd) (*treeController, error) {
	return &treeController{pgid: cmd.Process.Pid}, nil
}

type treeController struct {
	pgid int
}

func (t *treeController) terminate() {
	if t == nil || t.pgid <= 0 {
		return
	}
	err := syscall.Kill(-t.pgid, syscall.SIGKILL)
	if err != nil && !errors.Is(err, syscall.ESRCH) && !errors.Is(err, syscall.EPERM) {
		return
	}
}

func (t *treeController) waitGone(ctx context.Context) error {
	if t == nil || t.pgid <= 0 {
		return nil
	}
	for {
		err := syscall.Kill(-t.pgid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("process group %d still active: %w", t.pgid, ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (t *treeController) close() {}
