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

func TestRedactSecretsPrivateKeyBlocks(t *testing.T) {
	begin := "-----" + "BEGIN RSA PRIVATE KEY-----"
	end := "-----" + "END RSA PRIVATE KEY-----"
	otherEnd := "-----" + "END EC PRIVATE KEY-----"
	for _, tc := range []struct {
		name, input, expected string
		count                 int
	}{
		{"complete", "log: " + begin + "\r\nsynthetic-body\r\n" + end + "\r\nFAIL\r\n", strings.Repeat("[REDACTED: PEM private key]\n", 3) + "FAIL\n", 3},
		{"unterminated", begin + "\nsynthetic-body\npossible-secret", strings.Repeat("[REDACTED: PEM private key]\n", 2) + "[REDACTED: PEM private key]", 3},
		{"mismatched footer", begin + "\n" + otherEnd + "\nsynthetic-body\n" + end + "\nFAIL", strings.Repeat("[REDACTED: PEM private key]\n", 4) + "FAIL", 4},
		{"same-line", begin + "synthetic-body" + end + "\nFAIL", "[REDACTED: PEM private key]\nFAIL", 1},
		{"multiple blocks", begin + "\n" + end + " " + begin + "\nsecond-body\n" + end + "\nFAIL", strings.Repeat("[REDACTED: PEM private key]\n", 4) + "FAIL", 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, count := RedactSecrets(tc.input, nil)
			if got != tc.expected || count != tc.count {
				t.Errorf("redaction mismatch: count=%d; want %d; safe output=%q", count, tc.count, got)
			}
		})
	}
}
