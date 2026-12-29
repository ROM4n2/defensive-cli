package receipt

import (
	"fmt"
	"strings"
)

// CLIEventSummary carries one redacted local CLI friction event for terminal-only
// receipt rendering. Markdown exports strictly ignore this field.
type CLIEventSummary struct {
	Timestamp string
	Kind      string
	Command   string
	Version   string
	Detail    string
}

func sanitizeCLIEvents(items []CLIEventSummary) []CLIEventSummary {
	if len(items) == 0 {
		return nil
	}
	out := make([]CLIEventSummary, 0, len(items))
	for _, item := range items {
		kind := sanitizeLabel(item.Kind)
		if strings.TrimSpace(kind) == "" {
			continue
		}
		out = append(out, CLIEventSummary{
			Timestamp: sanitizeLabel(item.Timestamp),
			Kind:      kind,
			Command:   sanitizeLabel(item.Command),
			Version:   sanitizeLabel(item.Version),
			Detail:    sanitizeLabel(item.Detail),
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func renderCLIEventsText(b *strings.Builder, events []CLIEventSummary) {
	if len(events) == 0 {
		return
	}
	latest := events[len(events)-1].Kind
	fmt.Fprintf(b, "CLI notices: %d event(s), latest=%s — run `dfs-cli inspect --events`\n", len(events), latest)
}
