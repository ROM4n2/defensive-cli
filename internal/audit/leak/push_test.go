package leak

import (
	"regexp"
	"strings"
	"testing"
)

func TestScanPushCommitMessages(t *testing.T) {
	sha1 := strings.Repeat("a", 40)
	sha2 := strings.Repeat("b", 40)
	secret := "sk-" + strings.Repeat("C", 28)
	pkm := "coding-" + "vault-search"
	logText := strings.Join([]string{
		"@@C@@" + sha1,
		"feat: introduce " + secret,
		"second body line with " + pkm,
		"@@E@@",
		"@@C@@" + sha2,
		"chore: clean message",
		"token = " + secret + " # dfs-leak-ignore",
		"@@E@@",
	}, "\n") + "\n"

	hits := ScanPushCommitMessages(logText, Allowlist{}, nil)
	want := []string{
		"[LINE] commit:" + sha1[:10] + ": OpenAI/Anthropic key",
		"[PKM] commit:" + sha1[:10] + ": private vault/tooling reference '" + pkm + "'",
	}
	got := make([]string, 0, len(hits))
	for _, finding := range hits {
		got = append(got, finding.String())
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("commit message hits mismatch:\ngot  %v\nwant %v", got, want)
	}

	if empty := ScanPushCommitMessages("", Allowlist{}, nil); len(empty) != 0 {
		t.Fatalf("expected no hits for empty log, got %v", empty)
	}
}

func TestScanPushCommitDiffRulesAndExemptions(t *testing.T) {
	sha := strings.Repeat("c", 40)
	short := sha[:10]
	secret := "sk-" + strings.Repeat("D", 28)
	hostLine := "root = 'D:/" + "Users/alice/project'"
	extra, err := CompileExtraPatterns([]string{`CUSTOMTOK-[0-9]+`})
	if err != nil {
		t.Fatalf("CompileExtraPatterns: %v", err)
	}

	diff := strings.Join([]string{
		"diff --git a/.env b/.env",
		"--- /dev/null",
		"+++ b/.env",
		"@@ -0,0 +1 @@",
		"+FOO=bar",
		"diff --git a/.dfs/private.md b/.dfs/private.md",
		"--- /dev/null",
		"+++ b/.dfs/private.md",
		"@@ -0,0 +1 @@",
		"+hello",
		"diff --git a/old.py b/old.py",
		"--- a/old.py",
		"+++ /dev/null",
		"@@ -1 +0,0 @@",
		"-" + secret,
		"+after-deleted-file-should-be-ignored",
		"diff --git a/src/app.py b/src/app.py",
		"--- /dev/null",
		"+++ b/src/app.py",
		"@@ -0,0 +1,5 @@",
		"+KEY = '" + secret + "'",
		"+clean = 1",
		"+host = '" + hostLine + "'",
		"+moved = '" + hostLine + "'",
		"+custom = CUSTOMTOK-1234",
		"diff --git a/tests/fixtures/ok.py b/tests/fixtures/ok.py",
		"--- /dev/null",
		"+++ b/tests/fixtures/ok.py",
		"@@ -0,0 +1 @@",
		"+KEY = '" + secret + "'",
	}, "\n") + "\n"

	allowlist := Allowlist{PathGlobs: []string{"src/exempt-*"}}
	var callbackLines []string
	parentHasLine := func(content string) bool {
		callbackLines = append(callbackLines, content)
		return strings.Contains(content, "moved =")
	}

	findings := ScanPushCommitDiff(diff, sha, allowlist, extra, parentHasLine)
	var got []string
	for _, f := range findings {
		got = append(got, f.String())
	}
	want := []string{
		"[NAME] " + short + ":.env: sensitive filename in commit",
		"[PRIVATE] " + short + ":.dfs/private.md: private path in commit",
		"[LINE] " + short + ":src/app.py:1: OpenAI/Anthropic key",
		"[ABS_PATH] " + short + ":src/app.py:3: hardcoded machine-local absolute path",
		"[CUSTOM] " + short + ":src/app.py:5: repository rule 'CUSTOMTOK-[0-9]+' matched 'CUSTOMTOK-1234'",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("diff findings mismatch:\ngot  %v\nwant %v", got, want)
	}

	// Callback runs only for non-exempt lines that actually matched a rule (incl. moved line).
	if len(callbackLines) != 4 {
		t.Fatalf("expected parentHasLine callback exactly 4 times, got %d: %v", len(callbackLines), callbackLines)
	}
}

func TestScanPushCommitDiffAllowlistPathAndHunkLineNumbers(t *testing.T) {
	sha := strings.Repeat("d", 40)
	secret := "sk-" + strings.Repeat("E", 28)
	allowlist, err := ParseAllowlist([]byte("path:custom_allow/*\nALLOW_TOKEN_LINE\n"), ".dfs/leak-allowlist")
	if err != nil {
		t.Fatal(err)
	}
	diff := "+++ b/custom_allow/a.env\n@@ -0,0 +1 @@\n+K=" + secret + "\n" +
		"+++ b/notes.py\n@@ -10,2 +12,4 @@\n+ALLOW_ME\n+x = '" + secret + "' # ALLOW_TOKEN_LINE\n+y = 1\n+z = '" + secret + "'\n"
	findings := ScanPushCommitDiff(diff, sha, allowlist, []*regexp.Regexp{}, nil)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %v", findings)
	}
	want := "[LINE] " + sha[:10] + ":notes.py:15: OpenAI/Anthropic key"
	if findings[0].String() != want {
		t.Fatalf("got %q, want %q", findings[0].String(), want)
	}
}
