// Package process spawns user test engines with argv arrays, non-interactive stdin,
// root cwd, env overrides and concurrent stdout/stderr draining.
package process

import (
	"bytes"
	"errors"
	"io/fs"
	"os/exec"
)

type Result struct {
	Argv     []string
	ExitCode int
	Stdout   string
	Stderr   string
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

func Run(argv []string, dir string, env []string) (Result, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return Result{Argv: argv, ExitCode: 0, Stdout: stdout.String(), Stderr: stderr.String()}, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return Result{
			Argv: argv, ExitCode: exitErr.ExitCode(), Stdout: stdout.String(), Stderr: stderr.String(),
		}, nil
	}
	notFound := errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist)
	return Result{Argv: argv, ExitCode: 1}, &StartError{Argv0: argv[0], Err: err, NotFound: notFound}
}
