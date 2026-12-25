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
	if !strings.Contains(text, "CLI notices (last 7):") {
		t.Fatalf("missing notices header:\n%s", text)
	}
	if !strings.Contains(text, "dfs-cli inspect --events") {
		t.Fatalf("missing inspect --events pointer:\n%s", text)
	}
	// Oldest two (notice-1, notice-2) omitted; latest 5 (notice-3..notice-7) shown.
	for _, omitted := range []string{"notice-1", "notice-2"} {
		if strings.Contains(text, omitted) {
			t.Errorf("expected %q to be trimmed from compact notices:\n%s", omitted, text)
		}
	}
	for _, shown := range []string{"notice-3", "notice-4", "notice-5", "notice-6", "notice-7"} {
		if !strings.Contains(text, shown) {
			t.Errorf("expected %q in compact notices:\n%s", shown, text)
		}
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
