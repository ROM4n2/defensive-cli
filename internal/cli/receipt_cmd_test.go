package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestReceiptCommandFlagsAndErrors(t *testing.T) {
	code, out, errOut := execCLI("receipt", "--help")
	if code != 0 || !strings.Contains(out, "receipt") || !strings.Contains(out, "--json") || !strings.Contains(out, "--no-tree") || errOut != "" {
		t.Fatalf("receipt --help exit=%d stdout=%q stderr=%q", code, out, errOut)
	}
	for _, argv := range [][]string{
		{"receipt", "--format", "yaml"},
		{"receipt", "--format=yaml"},
		{"receipt", "--json", "--json"},
		{"receipt", "--no-tree", "--no-tree"},
		{"receipt", "--json", "--markdown"},
		{"receipt", "--json", "--format", "text"},
		{"receipt", "--json", "--format", "markdown"},
		{"receipt", "--markdown", "--format", "json"},
		{"receipt", "--markdown", "--format", "text"},
		{"receipt", "--bogus"},
		{"receipt", "extra"},
	} {
		code, _, errOut := execCLI(argv...)
		if code != 1 || !strings.HasPrefix(errOut, "[BLOCK] bad usage") {
			t.Errorf("%v exit=%d, want 1 with usage block, stderr=%q", argv, code, errOut)
		}
	}

	repo := initCLIRepo(t)
	for _, argv := range [][]string{
		{"-C", repo, "receipt", "--json"},
		{"-C", repo, "receipt", "--format", "json"},
		{"-C", repo, "receipt", "--format=json"},
		{"-C", repo, "receipt", "--json", "--format", "json"},
	} {
		rc, got, gotErr := execCLI(argv...)
		if rc != 0 || gotErr != "" {
			t.Fatalf("%v exit=%d stderr=%q", argv, rc, gotErr)
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(got), &parsed); err != nil {
			t.Fatalf("%v invalid JSON: %v\n%s", argv, err, got)
		}
		if parsed["schema_version"] != float64(1) || parsed["read_only"] != true || parsed["status"] != "no_evidence" {
			t.Fatalf("%v unexpected JSON: %v", argv, parsed)
		}
	}

	rc, got, gotErr := execCLI("-C", repo, "receipt", "--json", "--no-tree")
	if rc != 0 || gotErr != "" {
		t.Fatalf("receipt --json --no-tree exit=%d stderr=%q", rc, gotErr)
	}
	var noTreeParsed map[string]any
	if err := json.Unmarshal([]byte(got), &noTreeParsed); err != nil {
		t.Fatalf("receipt --json --no-tree invalid JSON: %v\n%s", err, got)
	}
	if noTreeParsed["tree_checked"] != false || noTreeParsed["tree"] != "" || noTreeParsed["status"] != "no_evidence" {
		t.Fatalf("receipt --json --no-tree unexpected JSON: %v", noTreeParsed)
	}
	for _, argv := range [][]string{
		{"-C", repo, "receipt", "--no-tree"},
		{"-C", repo, "receipt", "--markdown", "--no-tree"},
	} {
		rc, got, gotErr := execCLI(argv...)
		if rc != 0 || gotErr != "" || !strings.Contains(got, "not checked (--no-tree)") {
			t.Fatalf("%v exit=%d stdout=%q stderr=%q", argv, rc, got, gotErr)
		}
	}
}

func TestReceiptCommandOutsideRepoIsBlocked(t *testing.T) {
	dir := t.TempDir()
	code, _, errOut := execCLI("-C", dir, "receipt")
	if code != 1 || !strings.Contains(errOut, "[BLOCK] receipt: not inside a Git repository.") {
		t.Fatalf("exit=%d stderr=%q", code, errOut)
	}
	code, out, errOut := execCLI("-C", dir, "receipt", "--json")
	if code != 1 || out != "" || !strings.Contains(errOut, "[BLOCK] receipt: not inside a Git repository.") {
		t.Fatalf("--json outside repo exit=%d stdout=%q stderr=%q", code, out, errOut)
	}
}
