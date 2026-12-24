package check

import "fmt"

const maxSourceWarnings = 10

// Source length advisories are deliberately not Findings: they never affect
// baseline tolerance, emit-baseline, the exit code or the ratchet.
type sourceWarnings struct {
	total int
	items []Event
}

func (w *sourceWarnings) add(rel, detail string) {
	w.total++
	if len(w.items) < maxSourceWarnings {
		w.items = append(w.items, Event{Kind: EventNotice, Text: fmt.Sprintf("[BLOAT-WARN] %s: %s", rel, detail)})
	}
}

func (w *sourceWarnings) events() []Event {
	if w.total > len(w.items) {
		w.items = append(w.items, Event{Kind: EventNotice, Text: fmt.Sprintf("[BLOAT-WARN] %d source files above advisory; showing first %d", w.total, len(w.items))})
	}
	return w.items
}
