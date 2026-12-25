package receipt

import (
	"fmt"
	"strings"
)

const maxTerminalCLIEvents = 5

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
	fmt.Fprintf(b, "CLI notices (last %d):\n", len(events))
	shown := events
	if len(shown) > maxTerminalCLIEvents {
		shown = shown[len(shown)-maxTerminalCLIEvents:]
	}
	for _, ev := range shown {
		label := ev.Kind
		if ev.Command != "" {
			label += " (" + ev.Command + ")"
		}
		if ev.Timestamp != "" {
			label = "[" + ev.Timestamp + "] " + label
		}
		if ev.Detail != "" {
			b.WriteString("  - " + label + ": " + ev.Detail + "\n")
		} else {
			b.WriteString("  - " + label + "\n")
		}
	}
	b.WriteString("  run `dfs-cli inspect --events` for details (omitted from --markdown).\n")
}
