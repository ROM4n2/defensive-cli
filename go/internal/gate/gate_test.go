package gate

import (
	"strings"
	"testing"
)

const testTree = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func baseInput() Input {
	return Input{
		Entries:         []Change{{Code: "??", Rel: "dirty.py"}},
		ProtectedPaths:  []string{".github/workflows/**", ".dfs.toml", ".githooks/**", ".git/hooks/**"},
		SkipMarkers:     []string{"pytest.mark.skip", "t.Skip("},
		Files:           1,
		Lines:           1,
		HasTreeHash:     true,
		TreeHash:        testTree,
		ReceiptTree:     testTree,
		EvidenceMatches: true,
		MaxFiles:        30,
		MaxChangedLines: 900,
		MaxStopFailures: 3,
	}
}

func TestEvaluateAllowsCleanAndPrivateOnlyTrees(t *testing.T) {
	input := baseInput()
	input.Entries = nil
	verdict := Evaluate(input)
	if !verdict.Allow || verdict.NeedsReset {
		t.Fatalf("clean tree should allow silently: %+v", verdict)
	}

	input.Entries = []Change{{Code: "??", Rel: ".dfs/handoff.md"}, {Code: "??", Rel: ".worktrees/wt/a.py"}}
	input.FailCount = 2
	verdict = Evaluate(input)
	if !verdict.Allow || !verdict.NeedsReset {
		t.Fatalf("private zone must be ignored and counter reset: %+v", verdict)
	}
}

func TestEvaluateBasisDistinguishesCleanAndReceipt(t *testing.T) {
	input := baseInput()
	input.Entries = nil
	if v := Evaluate(input); !v.Allow || v.Basis != "clean" {
		t.Fatalf("clean basis = %+v", v)
	}
	input.Entries = []Change{{Code: "??", Rel: ".dfs/notes.md"}, {Code: "??", Rel: ".worktrees/w/a.go"}}
	if v := Evaluate(input); !v.Allow || v.Basis != "clean" {
		t.Fatalf("private-only basis = %+v", v)
	}
	input = baseInput()
	if v := Evaluate(input); !v.Allow || v.Basis != "receipt" {
		t.Fatalf("receipt basis = %+v", v)
	}
	input.EvidenceMatches = false
	if v := Evaluate(input); v.Allow || v.Basis != "" {
		t.Fatalf("blocked basis = %+v", v)
	}
}

func TestEvaluateProtectedPathsPrecedeBudgetAndSkip(t *testing.T) {
	input := baseInput()
	input.Entries = []Change{
		{Code: " M", Rel: ".github/workflows/ci.yml"},
		{Code: "??", Rel: "tests/test_new.py"},
	}
	input.AddedLines = []Line{{Rel: "tests/test_new.py", No: 1, Text: "@pytest.mark.skip"}}
	input.Files = 99
	input.Lines = 9999
	verdict := Evaluate(input)
	if verdict.Allow || verdict.Reason != "protected path modified: .github/workflows/ci.yml" {
		t.Fatalf("protected must win first: %+v", verdict)
	}
	if !strings.Contains(verdict.Action, "user's explicit approval") || !strings.HasSuffix(verdict.Action, "(attempt 1/3).") {
		t.Fatalf("unexpected action: %q", verdict.Action)
	}

	input.Entries = []Change{{Code: "??", Rel: "a.py"}}
	verdict = Evaluate(input)
	if !strings.HasPrefix(verdict.Reason, "diff budget exceeded: 99 file(s) / 9999 line(s) (limit 30 / 900)") {
		t.Fatalf("budget must precede skip: %+v", verdict)
	}
}

func TestEvaluateBudgetBoundaryAndLimitMessage(t *testing.T) {
	input := baseInput()
	input.Files = 30
	input.Lines = 900
	if verdict := Evaluate(input); !verdict.Allow {
		t.Fatalf("exact budget boundary should allow: %+v", verdict)
	}
	input.Files = 31
	verdict := Evaluate(input)
	if verdict.Reason != "diff budget exceeded: 31 file(s) / 900 line(s) (limit 30 / 900)" {
		t.Fatalf("unexpected wide reason: %q", verdict.Reason)
	}
	input = baseInput()
	input.Lines = 901
	verdict = Evaluate(input)
	if verdict.Reason != "diff budget exceeded: 1 file(s) / 901 line(s) (limit 30 / 900)" {
		t.Fatalf("unexpected tall reason: %q", verdict.Reason)
	}
}

func TestEvaluateSkipMarkersAndPragma(t *testing.T) {
	input := baseInput()
	input.AddedLines = []Line{
		{Rel: "tests/test_a.py", No: 4, Text: "@pytest.mark.skip"},
		{Rel: "tests/test_b.py", No: 7, Text: "@pytest.mark.skip  # dfs-allow-skip"},
		{Rel: "tests/test_c.py", No: 9, Text: "  t.Skip(\"later\")"},
	}
	verdict := Evaluate(input)
	if verdict.Reason != "newly added skip marker: tests/test_a.py:4: 'pytest.mark.skip' (+1 more)" {
		t.Fatalf("unexpected skip reason: %q", verdict.Reason)
	}
	if !strings.Contains(verdict.Action, "dfs-allow-skip") {
		t.Fatalf("unexpected skip action: %q", verdict.Action)
	}

	input.AddedLines = []Line{{Rel: "tests/test_b.py", No: 7, Text: "@pytest.mark.skip  # dfs-allow-skip"}}
	if verdict := Evaluate(input); !verdict.Allow {
		t.Fatalf("pragma must exempt only that line: %+v", verdict)
	}
}

func TestEvaluateTreeEvidenceAndRetryEscalation(t *testing.T) {
	input := baseInput()
	input.HasTreeHash = false
	verdict := Evaluate(input)
	if !strings.HasPrefix(verdict.Reason, "cannot compute the worktree tree hash") {
		t.Fatalf("unexpected tree-hash reason: %q", verdict.Reason)
	}

	input = baseInput()
	input.EvidenceMatches = false
	input.ReceiptTree = ""
	verdict = Evaluate(input)
	if verdict.Reason != "worktree does not match the last verified tree (verified=none, now=aaaaaaaaaa)" {
		t.Fatalf("unexpected mismatch reason: %q", verdict.Reason)
	}
	if verdict.NextFailCount != 1 || !verdict.Retry || !verdict.SaveState {
		t.Fatalf("first block should be retryable: %+v", verdict)
	}
	if !strings.HasSuffix(verdict.Action, "(attempt 1/3).") {
		t.Fatalf("unexpected attempt suffix: %q", verdict.Action)
	}

	input.FailCount = 1
	verdict = Evaluate(input)
	if !strings.HasSuffix(verdict.Action, "(attempt 2/3).") || verdict.NextFailCount != 2 {
		t.Fatalf("second block should be attempt 2: %+v", verdict)
	}

	input.FailCount = 2
	verdict = Evaluate(input)
	if verdict.Reason != "worktree does not match the last verified tree (verified=none, now=aaaaaaaaaa) — 3 consecutive blocks" {
		t.Fatalf("third block must escalate: %q", verdict.Reason)
	}
	if verdict.Retry || verdict.Action != "do not modify files again; stop and report the blocker to the user now." {
		t.Fatalf("third block must be terminal: %+v", verdict)
	}

	input.FailCount = 3
	verdict = Evaluate(input)
	if !strings.HasSuffix(verdict.Reason, "— 4 consecutive blocks") || verdict.NextFailCount != 4 {
		t.Fatalf("counter must keep increasing past the ceiling: %+v", verdict)
	}
}

func TestEvaluateMatchingEvidenceAllowsAndFlagsReset(t *testing.T) {
	input := baseInput()
	input.FailCount = 2
	verdict := Evaluate(input)
	if !verdict.Allow || !verdict.NeedsReset || verdict.SaveState {
		t.Fatalf("matching evidence should allow and reset: %+v", verdict)
	}
}

func TestGlobToRegex(t *testing.T) {
	cases := []struct {
		pattern string
		rel     string
		want    bool
	}{
		{".github/workflows/**", ".github/workflows/ci.yml", true},
		{".github/workflows/**", ".github/workflows/nested/deep.yml", true},
		{".github/workflows/**", ".github/other.yml", false},
		{"**/*.py", "a.py", true},
		{"**/*.py", "deep/a.py", true},
		{"*.py", "a.py", true},
		{"*.py", "deep/a.py", false},
		{"test?.py", "test1.py", true},
		{"test?.py", "test12.py", false},
	}
	for _, item := range cases {
		got := ProtectedHits([]Change{{Rel: item.rel}}, []string{item.pattern})
		if (len(got) > 0) != item.want {
			t.Errorf("pattern %q rel %q: got %v, want %v", item.pattern, item.rel, got, item.want)
		}
	}
}

func TestLineCountMatchesSplitlinesBoundaries(t *testing.T) {
	cases := map[string]int{
		"": 0, "a": 1, "a\n": 1, "a\nb": 2, "a\r\nb\r\n": 2, "a\rb": 2,
		"\n": 1, "\n\n": 2, "a\u2028b": 2,
	}
	for text, want := range cases {
		if got := LineCount(text); got != want {
			t.Errorf("LineCount(%q) = %d, want %d", text, got, want)
		}
	}
}
