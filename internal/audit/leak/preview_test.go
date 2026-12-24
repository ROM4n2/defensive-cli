package leak

import (
	"regexp"
	"strings"
	"testing"
)

func TestPreviewChunkBoundariesAndPEM(t *testing.T) {
	p := NewPreview(nil)
	begin := "-----" + "BEGIN RSA PRIVATE KEY-----"
	end := "-----" + "END RSA PRIVATE KEY-----"
	cases := []struct{ chunk, expected string }{
		{"ordinary progress...", "ordinary progress..."},
		{"\r\nsk-", "[REDACTED: incomplete output]"},
		{strings.Repeat("Z", 10), "[REDACTED: incomplete output]"},
		{strings.Repeat("Z", 18) + "\n", "[REDACTED: OpenAI/Anthropic key]"},
		{begin[:9], "[REDACTED: incomplete output]"},
		{begin[9:] + "\r", "[REDACTED: PEM private key]"},
		{"\nsynthetic-sensitive", "[REDACTED: incomplete output]"},
		{"-body\n", "[REDACTED: PEM private key]"},
		{"-----" + "END EC PRIVATE KEY-----\n", "[REDACTED: PEM private key]"},
		{"body-after-wrong-footer\n", "[REDACTED: PEM private key]"},
		{end[:12], "[REDACTED: incomplete output]"},
		{end[12:] + "\n", "[REDACTED: PEM private key]"},
		{"useful failure reason\n", "useful failure reason"},
	}
	for i, c := range cases {
		if got := p.Write(c.chunk); got != c.expected {
			t.Fatalf("chunk %d: expected %q", i, c.expected)
		}
	}
}

func TestPreviewANSIAndCustomPatterns(t *testing.T) {
	p := NewPreview([]*regexp.Regexp{regexp.MustCompile(`CORP-[0-9]+`)})
	if got := p.Write("CORP"); got != "[REDACTED: incomplete output]" {
		t.Fatal("custom partial exposed")
	}
	if got := p.Write("-123\n"); got != "[REDACTED: custom secret pattern]" {
		t.Fatal("custom pattern exposed")
	}
	if got := p.Write("safe diagnostic\n"); got != "safe diagnostic" {
		t.Fatal("safe line lost")
	}
	colored := "sk-" + "\x1b[31m" + strings.Repeat("Z", 28) + "\x1b[0m"
	if got := p.Write(colored + "\n"); got != "[REDACTED: OpenAI/Anthropic key]" {
		t.Fatal("ANSI bypass")
	}
	if got, _ := RedactSecrets(colored, nil); got != "[REDACTED: OpenAI/Anthropic key]" {
		t.Fatal("final ANSI bypass")
	}
}

func TestPreviewOversizedLineFailsClosed(t *testing.T) {
	p := NewPreview(nil)
	if got := p.Write(strings.Repeat("a", previewLineLimit)); len(got) > previewLineLimit {
		t.Fatal("preview grew unbounded")
	}
	if got := p.Write("a\n"); !strings.Contains(got, "withheld") {
		t.Fatal("oversized line not withheld")
	}
	if got := p.Write("synthetic-body\n"); !strings.Contains(got, "withheld") {
		t.Fatal("unknown PEM state disclosed")
	}
	if p.partial != "" {
		t.Fatal("oversized raw line retained")
	}
}
