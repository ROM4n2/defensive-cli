package cli

import (
	"strings"
	"testing"
)

func TestReceiptCommandFlagsAndErrors(t *testing.T) {
	code, out, errOut := execCLI("receipt", "--help")
	if code != 0 || !strings.Contains(out, "receipt") || errOut != "" {
		t.Fatalf("receipt --help exit=%d stdout=%q stderr=%q", code, out, errOut)
	}
	for _, argv := range [][]string{
		{"receipt", "--format", "json"},
		{"receipt", "--format=json"},
		{"receipt", "--bogus"},
		{"receipt", "extra"},
	} {
		code, _, errOut := execCLI(argv...)
		if code != 1 || !strings.HasPrefix(errOut, "[BLOCK] bad usage") {
			t.Errorf("%v exit=%d, want 1 with usage block, stderr=%q", argv, code, errOut)
		}
	}
}

func TestReceiptCommandOutsideRepoIsBlocked(t *testing.T) {
	dir := t.TempDir()
	code, _, errOut := execCLI("-C", dir, "receipt")
	if code != 1 || !strings.Contains(errOut, "[BLOCK] receipt: not inside a Git repository.") {
		t.Fatalf("exit=%d stderr=%q", code, errOut)
	}
}
