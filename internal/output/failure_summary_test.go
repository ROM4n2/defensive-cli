package output

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestFailureSummaryPreservesBuriedGoFailure(t *testing.T) {
	text := strings.Repeat("setup noise\n", 10) +
		"--- FAIL: TestAuth (0.02s)\n    auth_test.go:42: token expired\n\n" +
		strings.Repeat("subsequent passing log\n", 150) +
		"FAIL\texample.com/app/auth\t0.12s\n"
	var buf strings.Builder
	FailureTail(&buf, text)
	got := buf.String()
	for _, want := range []string{"--- FAIL: TestAuth", "auth_test.go:42: token expired", "... (10 earlier line(s) omitted)", "intermediate line(s) omitted", "FAIL\texample.com/app/auth"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if len(got) > timeoutMaxBytes || !utf8.ValidString(got) {
		t.Fatalf("summary exceeds budget or invalid utf8: len=%d", len(got))
	}
}

func TestFailureSummaryPreservesBuriedPytestFailure(t *testing.T) {
	text := "=== FAILURES ===\n___ test_login ___\nAssertionError: 401 != 200\n\n" +
		strings.Repeat("captured log line\n", 150) +
		"FAILED tests/test_auth.py::test_login - AssertionError: 401 != 200\n1 failed\n"
	var buf strings.Builder
	FailureTail(&buf, text)
	got := buf.String()
	for _, want := range []string{"=== FAILURES ===", "AssertionError: 401 != 200", "FAILED tests/test_auth.py::test_login"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if len(got) > timeoutMaxBytes {
		t.Fatalf("summary exceeds budget: %d", len(got))
	}
}

func TestFailureSummaryBoundsOversizedUTF8WithoutAnchor(t *testing.T) {
	text := strings.Repeat("长行输出", 2500) + "\nend\n"
	var buf strings.Builder
	FailureTail(&buf, text)
	got := buf.String()
	if len(got) > timeoutMaxBytes || !utf8.ValidString(got) || !strings.Contains(got, "end") {
		t.Fatalf("oversized fallback invalid: len=%d valid=%v", len(got), utf8.ValidString(got))
	}
}

func TestRunLogNoticeVariants(t *testing.T) {
	var buf strings.Builder
	RunLogNotice(&buf, `C:\repo\.git\dfs-last-run.log`, false, 0, "")
	if got := buf.String(); got != "[NOTE] full output saved: C:/repo/.git/dfs-last-run.log (read on demand; do not re-run)\n" {
		t.Fatalf("plain notice = %q", got)
	}
	buf.Reset()
	RunLogNotice(&buf, "/repo/.git/dfs-last-run.log", true, 2, "")
	if got := buf.String(); !strings.Contains(got, "truncated to 1 MiB, 2 sensitive line(s) redacted") {
		t.Fatalf("qualified notice = %q", got)
	}
	buf.Reset()
	RunLogNotice(&buf, "", false, 0, "permission denied")
	if got := buf.String(); got != "[NOTE] full output not saved (permission denied)\n" {
		t.Fatalf("error notice = %q", got)
	}
}
