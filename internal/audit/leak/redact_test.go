package leak

import (
	"regexp"
	"strings"
	"testing"
)

func TestRedactSecretsRedactsBuiltInAndExtraWhileKeepingPaths(t *testing.T) {
	secret := "sk-" + strings.Repeat("A", 28)
	hostPath := "C:/" + "Users/alice/project/app_test.go:42: boom"
	extra := []*regexp.Regexp{regexp.MustCompile(`CORP-[0-9]{4}`)}
	input := strings.Join([]string{
		"=== RUN   TestAuth",
		"token=" + secret,
		"ref=CORP-1234",
		hostPath,
		"--- FAIL: TestAuth (0.01s)",
	}, "\r\n")

	got, count := RedactSecrets(input, extra)
	if count != 2 {
		t.Fatalf("redacted count = %d, want 2\n%s", count, got)
	}
	if strings.Contains(got, secret) || strings.Contains(got, "CORP-1234") {
		t.Fatalf("secret leaked after redaction:\n%s", got)
	}
	if !strings.Contains(got, "[REDACTED:") || !strings.Contains(got, "[REDACTED: custom secret pattern]") {
		t.Fatalf("missing redaction placeholders:\n%s", got)
	}
	if !strings.Contains(got, hostPath) || !strings.Contains(got, "--- FAIL: TestAuth") {
		t.Fatalf("local stack path or test line altered:\n%s", got)
	}
}

func TestRedactSecretsLeavesCleanTextUntouched(t *testing.T) {
	input := "ok  example.com/pkg 0.01s\nPASS\n"
	got, count := RedactSecrets(input, nil)
	if count != 0 || got != input {
		t.Fatalf("clean text mutated: count=%d got=%q", count, got)
	}
}
