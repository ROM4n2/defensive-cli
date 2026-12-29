package check

import "fmt"

const maxSourceWarnings = 10

// Source length advisories are deliberately not Findings: they never affect
// baseline tolerance, emit-baseline, the exit code or the ratchet.
type sourceWarnings struct {
	changedOnly    bool
	changedSet     map[string]bool
	unchangedTotal int
	total          int
	items          []Event
}

func (w *sourceWarnings) add(rel, detail string) {
	if w.changedOnly && !w.changedSet[rel] {
		w.unchangedTotal++
		return
	}
	w.total++
	if len(w.items) < maxSourceWarnings {
		w.items = append(w.items, Event{Kind: EventNotice, Text: fmt.Sprintf("[BLOAT-WARN] %s: %s", rel, detail)})
	}
}

func (w *sourceWarnings) events() []Event {
	out := append([]Event(nil), w.items...)
	if w.total > len(w.items) {
		out = append(out, Event{Kind: EventNotice, Text: fmt.Sprintf("[BLOAT-WARN] %d source files above advisory; showing first %d", w.total, len(w.items))})
	}
	if w.unchangedTotal > 0 {
		out = append(out, Event{Kind: EventNotice, Text: fmt.Sprintf("[BLOAT-WARN] %d unchanged tracked file(s) above advisory line limit", w.unchangedTotal)})
	}
	return out
}
