// Command processprobe is a test-only adapter exposing internal/process to the
// Python contract tests. ADR-0002 classifies packages under tests/ as test code;
// this probe is never shipped in the CLI binary.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/go/internal/process"
)

type output struct {
	Outcome      string   `json:"outcome"`
	ExitCode     int      `json:"exit_code"`
	Stdout       string   `json:"stdout"`
	Stderr       string   `json:"stderr"`
	CleanupError string   `json:"cleanup_error"`
	Error        string   `json:"error"`
	NotFound     bool     `json:"not_found"`
	Argv         []string `json:"argv"`
}

func waitForFile(path string, ready func([]byte) bool, done <-chan struct{}) bool {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-done:
			return false
		default:
		}
		if body, err := os.ReadFile(path); err == nil && ready(body) {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func main() {
	timeout := flag.Duration("timeout", 0, "process timeout (0 disables)")
	cancelAfter := flag.Duration("cancel-after", 0, "cancel the context after this delay")
	cancelWhenFile := flag.String("cancel-when-file", "", "cancel once this file contains two pid lines")
	dir := flag.String("dir", "", "working directory")
	flag.Parse()

	argv := flag.Args()
	ctx := context.Background()
	if *cancelAfter > 0 || *cancelWhenFile != "" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		if *cancelAfter > 0 {
			go func() {
				time.Sleep(*cancelAfter)
				cancel()
			}()
		}
		if *cancelWhenFile != "" {
			stop := make(chan struct{})
			defer close(stop)
			go func() {
				waitForFile(*cancelWhenFile, func(body []byte) bool {
					return len(strings.Fields(string(body))) >= 2
				}, stop)
				cancel()
			}()
		}
	}

	result, err := process.Run(ctx, process.Request{
		Argv: argv, Dir: *dir, Env: os.Environ(), Timeout: *timeout,
	})
	payload := output{
		Outcome:  result.Outcome.String(),
		ExitCode: result.ExitCode,
		Stdout:   result.Stdout,
		Stderr:   result.Stderr,
		Argv:     result.Argv,
	}
	if result.CleanupError != nil {
		payload.CleanupError = result.CleanupError.Error()
	}
	if err != nil {
		payload.Outcome = "start_failed"
		payload.Error = err.Error()
		var start *process.StartError
		if errors.As(err, &start) {
			payload.NotFound = start.NotFound
		}
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetEscapeHTML(false)
	if encodeErr := encoder.Encode(payload); encodeErr != nil {
		fmt.Fprintln(os.Stderr, encodeErr)
		os.Exit(1)
	}
}
