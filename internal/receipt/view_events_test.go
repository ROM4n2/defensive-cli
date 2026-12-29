package receipt

import (
	"fmt"
	"strings"
	"testing"
)

func TestViewCLIEventsTextVsMarkdown(t *testing.T) {
	const current = "0123456789abcdef0123456789abcdef01234567"
	base := ViewInput{
		HasReceipt:       true,
		TreeHash:         current,
		Target:           "all",
		VerifiedAt:       "2026-12-25T00:00:00+00:00",
		CurrentTree:      current,
		CurrentTreeKnown: true,
		Worktree:         "repo",
		ConfigCommand:    []string{"go", "test", "./..."},
	}

	// Zero events: text output must not contain CLI notices or pointer.
	noEventsView := Describe(base)
	textEmpty := noEventsView.RenderText()
	if strings.Contains(textEmpty, "CLI notices") || strings.Contains(textEmpty, "inspect --events") {
		t.Fatalf("empty events unexpectedly altered text output:\n%s", textEmpty)
	}
	mdEmpty := noEventsView.RenderMarkdown()

	// Seven events: terminal shows compact notices with max 5 (latest 5) + pointer.
	withEvents := base
	for i := 1; i <= 7; i++ {
		withEvents.CLIEvents = append(withEvents.CLIEvents, CLIEventSummary{
			Timestamp: fmt.Sprintf("2026-12-25T00:00:%02dZ", i),
			Kind:      "impact_fallback",
			Command:   "run",
			Version:   "5.0.1",
			Detail:    fmt.Sprintf("notice-%d", i),
		})
	}
	view := Describe(withEvents)
	text := view.RenderText()
	if !strings.HasPrefix(text, textEmpty) {
		t.Fatalf("expected CLI notices to be appended without altering existing lines:\nGOT:\n%s\nBASE:\n%s", text, textEmpty)
	}
	wantLine := "CLI notices: 7 event(s), latest=impact_fallback — run `dfs-cli inspect --events`\n"
	if !strings.HasSuffix(text, wantLine) {
		t.Fatalf("expected single compact notices line %q, got:\n%s", wantLine, text)
	}
	if strings.Contains(text, "notice-1") || strings.Contains(text, "notice-7") {
		t.Fatalf("compact receipt notices must not dump event details:\n%s", text)
	}

	// Markdown MUST strictly exclude CLI events and remain byte-for-byte identical.
	md := view.RenderMarkdown()
	if md != mdEmpty {
		t.Fatalf("markdown output must exclude CLI events:\nGOT:\n%s\nWANT:\n%s", md, mdEmpty)
	}
	if strings.Contains(md, "CLI notices") || strings.Contains(md, "notice-7") || strings.Contains(md, "inspect --events") {
		t.Fatalf("markdown leaked CLI events:\n%s", md)
	}
}
