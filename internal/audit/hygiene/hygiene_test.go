package hygiene

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDefaultConfigAndParseOverrides(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.MaxBytes != DefaultMaxBytes || cfg.MaxSourceLines != DefaultMaxSourceLines || !cfg.RequireEOLPin {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	raw := []byte(`{
		"max_bytes": 1024,
		"max_source_lines": 50,
		"large_file_patterns": {"data/raw/**": 4096, "bad": 0},
		"context_budgets": {"AGENTS.md": [10, 200], "other.md": [1]},
		"require_eol_pin": false,
		"ratchet": {"LARGE|data": 2, "ABS_PATH|docs": -1, "bad": "x"},
		"custom": [1, 2]
	}`)
	parsed, err := ParseConfig(raw)
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	if parsed.MaxBytes != 1024 || parsed.MaxSourceLines != 50 || parsed.RequireEOLPin {
		t.Fatalf("overrides not applied: %+v", parsed)
	}
	if parsed.LargeFilePatterns["data/raw/**"] != 4096 || len(parsed.LargeFilePatterns) != 1 {
		t.Fatalf("patterns = %+v", parsed.LargeFilePatterns)
	}
	if parsed.ContextBudgets["AGENTS.md"] != [2]int{10, 200} || len(parsed.ContextBudgets) != 1 {
		t.Fatalf("budgets = %+v", parsed.ContextBudgets)
	}
	if parsed.Ratchet["LARGE|data"] != 2 || len(parsed.Ratchet) != 1 {
		t.Fatalf("ratchet = %+v", parsed.Ratchet)
	}
	encoded, err := BuildBaselinePayload(parsed.Existing, map[string]int{"LARGE|data": 2}, "abc1234")
	if err != nil {
		t.Fatalf("BuildBaselinePayload: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatalf("payload JSON: %v", err)
	}
	if payload["max_bytes"].(float64) != 1024 {
		t.Fatalf("existing settings dropped: %v", payload)
	}
	if _, ok := payload["custom"]; !ok {
		t.Fatalf("unknown existing keys should be preserved: %v", payload)
	}
	if _, ok := payload["ratchet"].(map[string]any); !ok {
		t.Fatalf("ratchet missing: %v", payload)
	}
}

func TestParseConfigRejectsMalformedJSONAndNonObject(t *testing.T) {
	if _, err := ParseConfig([]byte("{bad")); err == nil || !strings.Contains(err.Error(), "data/repo_hygiene.json is not valid JSON:") {
		t.Fatalf("malformed error = %v", err)
	}
	if _, err := ParseConfig([]byte("[]")); err == nil || !strings.Contains(err.Error(), "must contain a JSON object") {
		t.Fatalf("array error = %v", err)
	}
}

func TestParseModuleBudgetsValidation(t *testing.T) {
	budgets, err := ParseModuleBudgets([]byte(`{"_doc": "ignored", "a\\b.py": 10}`))
	if err != nil {
		t.Fatalf("ParseModuleBudgets: %v", err)
	}
	if budgets["a/b.py"] != 10 {
		t.Fatalf("budgets = %v", budgets)
	}
	for _, bad := range []string{`{"x.py": 0}`, `{"x.py": 1.5}`, `{"x.py": true}`, `[]`, `{bad`} {
		if _, err := ParseModuleBudgets([]byte(bad)); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}

func TestCheckBlobFindingsOrderAndPragmas(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxBytes = 16
	cfg.MaxSourceLines = 2
	cfg.ContextBudgets = map[string][2]int{"AGENTS.md": {1, 10}}
	ctx := BlobContext{Config: cfg, ModuleBudgets: map[string]int{"notes.md": 1}}
	blob := []byte("line1\n" + strings.Repeat("x", 20) + "\n")
	findings := CheckBlob("notes.md", blob, ctx)
	joined := ""
	for _, finding := range findings {
		joined += finding.String() + "\n"
	}
	if !strings.Contains(joined, "[LARGE] notes.md:") || !strings.Contains(joined, "[MODULE_BUDGET] notes.md:") {
		t.Fatalf("findings = %s", joined)
	}

	pragmaBlob := []byte("git:allow-large-file git:allow-bloat\nline2\n")
	cfg2 := DefaultConfig()
	cfg2.MaxBytes = 4
	cfg2.MaxSourceLines = 1
	findings = CheckBlob("big.go", pragmaBlob, BlobContext{Config: cfg2})
	for _, finding := range findings {
		if finding.Tag == "LARGE" || finding.Tag == "BLOAT" {
			t.Fatalf("pragmas should suppress LARGE/BLOAT: %v", findings)
		}
	}
	conflictFindings := CheckBlob("c.txt", []byte("<"+"<"+"<"+"<"+"<"+"<"+"<"+" HEAD\n"), BlobContext{Config: DefaultConfig()})
	if len(conflictFindings) != 1 || conflictFindings[0].Tag != "CONFLICT" || conflictFindings[0].Line != 1 {
		t.Fatalf("conflict findings = %v", conflictFindings)
	}
	absFindings := CheckBlob("d.txt", []byte("path C:/Users/alice/x\n"), BlobContext{Config: DefaultConfig()}) // git:allow-abs-path
	if len(absFindings) != 1 || absFindings[0].Tag != "ABS_PATH" {
		t.Fatalf("abs findings = %v", absFindings)
	}
	absIgnored := CheckBlob("d.txt", []byte("path C:/Users/alice/x git:allow-abs-path\n"), BlobContext{Config: DefaultConfig()})
	if len(absIgnored) != 0 {
		t.Fatalf("pragma did not exempt: %v", absIgnored)
	}
	prefixed := CheckBlob("d.txt", []byte("prefixaC:/Users/alice/x\n"), BlobContext{Config: DefaultConfig()})
	if len(prefixed) != 0 {
		t.Fatalf("alphanumeric prefix should guard drive-letter match: %v", prefixed)
	}
}

func TestPythonFileRequiresSyntaxCheck(t *testing.T) {
	findings := CheckBlob("app.py", []byte("VALUE = 1\n"), BlobContext{Config: DefaultConfig()})
	if len(findings) != 1 || findings[0].Tag != "SYNTAX_UNAVAILABLE" {
		t.Fatalf("findings = %v", findings)
	}
	syntax := func(rel, text string) *SyntaxIssue { return &SyntaxIssue{Line: 2, Message: "bad"} }
	findings = CheckBlob("app.py", []byte("VALUE = 1\n"), BlobContext{Config: DefaultConfig(), PythonSyntax: syntax})
	if len(findings) != 1 || findings[0].Tag != "SYNTAX" || findings[0].Line != 2 {
		t.Fatalf("findings = %v", findings)
	}
}

func TestBaselineToleranceAndRatchet(t *testing.T) {
	findings := []Finding{
		{Tag: "ABS_PATH", Rel: "docs/a.md", Line: 1, Detail: "x"},
		{Tag: "ABS_PATH", Rel: "docs/b.md", Line: 1, Detail: "x"},
		{Tag: "CONFLICT", Rel: "docs/c.md", Line: 1, Detail: "x"},
		{Tag: "LARGE", Rel: "AGENTS.md", Detail: "x"},
	}
	kept, report := ApplyBaselineTolerance(findings, map[string]int{"ABS_PATH|docs": 1})
	if len(kept) != 3 || report["ABS_PATH|docs"] != [2]int{1, 2} {
		t.Fatalf("kept=%v report=%v", kept, report)
	}
	if kept[0].Tag != "ABS_PATH" || kept[0].Rel != "docs/b.md" {
		t.Fatalf("first kept = %v", kept[0])
	}
	if tail := SuppressionTail(report); tail != " (baseline tolerated: ABS_PATH|docs 1/2)" {
		t.Fatalf("tail = %q", tail)
	}
	if counts := CountBaselineBuckets(findings); counts["ABS_PATH|docs"] != 2 || counts["LARGE|<root>"] != 1 {
		t.Fatalf("counts = %v", counts)
	}

	parsed, err := ParseConfig([]byte(`{"ratchet": {"ABS_PATH|docs": 2, "LARGE|data": 1}}`))
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	if raised := CompareRatchet(map[string]int{"ABS_PATH|docs": 1, "LARGE|data": 1}, parsed); len(raised) != 1 || raised[0] != "ABS_PATH|docs: 1 -> 2" {
		t.Fatalf("raised = %v", raised)
	}
	if raised := CompareRatchet(map[string]int{"ABS_PATH|docs": 2, "LARGE|data": 2}, parsed); len(raised) != 0 {
		t.Fatalf("unexpected raised = %v", raised)
	}
	if raised := CompareRatchet(map[string]int{"ABS_PATH|docs": 2}, parsed); len(raised) != 1 || raised[0] != "LARGE|data: 0 -> 1" {
		t.Fatalf("raised = %v", raised)
	}
}

func TestCheckGitattributesPins(t *testing.T) {
	findings := CheckGitattributesPins(true, nil, true)
	if len(findings) != 1 || findings[0].String() != "[EOL_PIN] no attributes source found: .githooks/** text eol=lf" {
		t.Fatalf("missing pin = %v", findings)
	}
	findings = CheckGitattributesPins(true, []string{"other line"}, true)
	if len(findings) != 1 || findings[0].String() != "[EOL_PIN] no attributes source carries pin: .githooks/** text eol=lf" {
		t.Fatalf("carry pin = %v", findings)
	}
	if findings := CheckGitattributesPins(true, []string{"  .githooks/** text eol=lf  "}, true); len(findings) != 0 {
		t.Fatalf("pinned unexpectedly failed: %v", findings)
	}
	if findings := CheckGitattributesPins(false, nil, true); len(findings) != 0 {
		t.Fatalf("no hooks should pass: %v", findings)
	}
	if findings := CheckGitattributesPins(true, nil, false); len(findings) != 0 {
		t.Fatalf("disabled pin should pass: %v", findings)
	}
}

func TestStaleModuleBudgets(t *testing.T) {
	findings := StaleModuleBudgets([]string{"a.py"}, map[string]int{"a.py": 5, "gone.py": 3, "exists.py": 1}, map[string]bool{"exists.py": true})
	if len(findings) != 1 || findings[0].String() != "[MODULE_BUDGET] gone.py: declared in data/module_budgets.json but not tracked (remove the entry or restore the module)" {
		t.Fatalf("findings = %v", findings)
	}
}

func TestSuffixAndLines(t *testing.T) {
	if pySuffix(".env") != "" || pySuffix("a.b.") != "." || pySuffix("a/b.PY") != ".py" {
		t.Fatalf("suffix mismatch")
	}
	lines := Lines("a\r\nb\rc\n")
	if len(lines) != 3 || lines[0] != "a" || lines[1] != "b" || lines[2] != "c" {
		t.Fatalf("lines = %#v", lines)
	}
}
