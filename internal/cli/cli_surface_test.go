package cli

import (
	"bytes"
	"strings"
	"testing"
)

func execCLI(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := Main(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestHelpListsEveryKeptFlagAndTopLevelOptions(t *testing.T) {
	code, out, errOut := execCLI("--help")
	if code != 0 {
		t.Fatalf("--help exit=%d stderr=%q", code, errOut)
	}
	for _, token := range []string{
		"-C", "run", "--acceptance", "--discover", "--fresh",
		"check", "--mode", "--only", "--emit-baseline", "--ratchet-guard", "--structure-base",
		"handoff", "rotate", "verify", "--target", "--json",
		"receipt", "--format", "--markdown",
		"install", "--agent", "--dry-run", "--print", "inspect", "--toml", "--schema",
	} {
		if !strings.Contains(out, token) {
			t.Errorf("--help missing %q:\n%s", token, out)
		}
	}
	for _, sub := range [][]string{{"run", "--help"}, {"check", "--help"}, {"handoff", "--help"}, {"receipt", "--help"}, {"install", "--help"}, {"inspect", "--help"}} {
		rc, subOut, subErr := execCLI(sub...)
		if rc != 0 || !strings.Contains(subOut, "usage: dfs-cli") {
			t.Errorf("%v exit=%d stdout=%q stderr=%q", sub, rc, subOut, subErr)
		}
		if subOut == out {
			t.Errorf("%v should return dedicated subcommand help, not top-level help", sub)
		}
	}
}

func TestVersionFlagReportsVersion(t *testing.T) {
	code, out, errOut := execCLI("--version")
	if code != 0 || !strings.HasPrefix(out, "dfs-cli ") || errOut != "" {
		t.Fatalf("--version exit=%d stdout=%q stderr=%q", code, out, errOut)
	}
	code, vOut, errOut := execCLI("version")
	if code != 0 || vOut != "dfs-cli "+version+"\n" || errOut != "" {
		t.Fatalf("version exit=%d stdout=%q stderr=%q", code, vOut, errOut)
	}
	code, vOut, errOut = execCLI("version", "x")
	if code != 1 || vOut != "" || !strings.Contains(errOut, "[BLOCK]") {
		t.Fatalf("version x exit=%d stdout=%q stderr=%q", code, vOut, errOut)
	}
}

func TestRemovedCommandsAndUsageErrorsExitOneWithTwoLineBlock(t *testing.T) {
	cases := [][]string{
		{"ledger"},
		{"gate"},
		{"verify-stop"},
		{"bench"},
		{"ship"},
		{"repo"},
		{"leak-check"},
		{"check", "--mode", "nonsense"},
		{"handoff"},
		{"inspect", "--fresh"},
		{"inspect", "--toml", "--toml"},
		{"run", "--discover", "server/..."},
		{"run", "--discover", "--acceptance"},
		{"check", "--structure-base", "HEAD"},
		{"check", "--mode", "ci", "--only", "leak", "--structure-base", "HEAD"},
		{"check", "--mode", "ci", "--emit-baseline", "--structure-base", "HEAD"},
	}
	for _, argv := range cases {
		code, _, errOut := execCLI(argv...)
		if code != 1 {
			t.Errorf("%v exit=%d, want 1 (stderr=%q)", argv, code, errOut)
		}
		lines := strings.Split(strings.TrimSuffix(errOut, "\n"), "\n")
		if len(lines) != 2 || !strings.HasPrefix(lines[0], "[BLOCK] bad usage") || !strings.HasPrefix(lines[1], "[NEXT] ") {
			t.Errorf("%v stderr must be 2-line [BLOCK]/[NEXT] block, got %q", argv, errOut)
		}
	}
}
