package process

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestRunCapturesDualStreamsAndExitCode(t *testing.T) {
	if os.Getenv("DFS_PROCESS_HELPER") == "1" {
		fmt.Fprint(os.Stdout, "stdout-line")
		fmt.Fprint(os.Stderr, "stderr-line")
		os.Exit(7)
	}
	t.Setenv("DFS_PROCESS_HELPER", "1")
	result, err := Run([]string{os.Args[0], "-test.run=TestRunCapturesDualStreamsAndExitCode"}, t.TempDir(), os.Environ())
	if err != nil {
		t.Fatalf("unexpected start error: %v", err)
	}
	if result.ExitCode != 7 {
		t.Fatalf("ExitCode = %d, want 7", result.ExitCode)
	}
	if result.Stdout != "stdout-line" || result.Stderr != "stderr-line" {
		t.Fatalf("streams mismatch: stdout=%q stderr=%q", result.Stdout, result.Stderr)
	}
}

func TestRunClassifiesStartErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing-engine-binary")
	_, err := Run([]string{missing}, t.TempDir(), os.Environ())
	var startErr *StartError
	if !errors.As(err, &startErr) {
		t.Fatalf("expected StartError, got %v", err)
	}
	if !startErr.NotFound {
		t.Fatalf("missing executable path must be classified NotFound: %+v", startErr)
	}
	_, err = Run([]string{"definitely-not-real-engine-xyz"}, t.TempDir(), os.Environ())
	if !errors.As(err, &startErr) || !startErr.NotFound {
		t.Fatalf("missing PATH engine must be classified NotFound: %v", err)
	}
}
