package receipt

import (
	"fmt"
	"html"
	"strings"
	"unicode"
)

func (v View) scopeText() string {
	switch v.Scope {
	case ScopeFull:
		return "full (all)"
	case ScopeScoped:
		return "scoped (" + v.ScopeLabel + ") — partial, not the full suite"
	case ScopeImpact:
		return "impact (" + v.ScopeLabel + ") — partial, not the full suite"
	case ScopeAcceptance:
		return "independent acceptance (acceptance)"
	default:
		return "unknown"
	}
}

func (v View) statusText() string {
	switch v.Status {
	case StatusNoEvidence:
		return "no evidence"
	case StatusCurrent:
		return "current — receipt matches the current tree"
	case StatusExpired:
		return "expired — worktree changed after verification"
	default:
		if v.TreeSkipped {
			return "unknown — tree freshness not checked (--no-tree)"
		}
		return "unknown"
	}
}

func (v View) sourceText() string {
	switch v.Source {
	case SourceExecuted:
		return "executed — tests ran directly for this receipt"
	case SourceReused:
		return "reused — satisfied from matching verified cache"
	case SourceMixed:
		return "mixed — affected units executed; unchanged units reused from baseline"
	}
	if v.CacheRecordMatches {
		return "unknown — matching last-pass metadata; execution and reuse cannot be distinguished"
	}
	return "unknown — receipt does not record execution or reuse provenance"
}

func (v View) statusWord() string {
	switch v.Status {
	case StatusNoEvidence:
		return "no evidence"
	case StatusCurrent:
		return "current"
	case StatusExpired:
		return "expired"
	default:
		return "unknown"
	}
}

func (v View) sourceWord() string {
	switch v.Source {
	case SourceExecuted:
		return "executed"
	case SourceReused:
		return "reused"
	case SourceMixed:
		return "mixed"
	default:
		return "unknown"
	}
}

func (v View) acceptanceCompact() string {
	switch {
	case v.AcceptanceVerified:
		return "verified (recorded tree)"
	case v.Scope == ScopeAcceptance:
		return "mismatch"
	case !v.HasReceipt:
		return "not recorded"
	default:
		return "none"
	}
}

func formatSkippedModules(mods []SkippedModule) string {
	parts := make([]string, len(mods))
	for i, mod := range mods {
		parts[i] = mod.Path + " (" + mod.Reason + ")"
	}
	return strings.Join(parts, ", ")
}

// RenderText renders a compact, Agent-First terminal summary (read-only).
func (v View) RenderText() string {
	var b strings.Builder
	if !v.HasReceipt {
		b.WriteString("receipt: no evidence — no receipt exists for this worktree (targeted passes write no receipt)\n")
	} else {
		meta := "scope=" + v.ScopeLabel
		if v.Runner != "" {
			meta += ", runner=" + v.Runner
		}
		meta += ", source=" + v.sourceWord()
		if len(v.SkippedModules) > 0 {
			meta += fmt.Sprintf(", skipped_modules=%d", len(v.SkippedModules))
		}
		if v.CacheRecordMatches && v.Source == SourceUnknown {
			meta += "; matching last-pass metadata"
		}
		fmt.Fprintf(&b, "receipt: %s (%s)\n", v.statusWord(), meta)
	}
	b.WriteString("worktree: " + v.Worktree)
	if v.Head != "" {
		b.WriteString(" @ HEAD " + v.Head)
	}
	if v.TreeSkipped {
		b.WriteString(" / tree not checked (--no-tree)\n")
	} else {
		b.WriteString(" / tree " + v.CurrentTree + "\n")
	}
	if v.HasReceipt {
		if v.TreeHash != "" && v.Status != StatusCurrent {
			b.WriteString("receipt_tree: " + v.TreeHash + "\n")
		}
		b.WriteString("verified_at: " + v.VerifiedAt + "\n")
		if v.CommandKnown {
			line := "command: " + v.Command
			if v.AcceptanceVerified {
				line += " (verified by acceptance key)"
			}
			b.WriteString(line + "\n")
		} else {
			b.WriteString("command: unknown (legacy receipt)\n")
			if v.ConfigCommand != "" {
				b.WriteString("configured_command: " + v.ConfigCommand + "\n")
			}
		}
		if v.BaselineTree != "" {
			b.WriteString("baseline: " + v.BaselineTree + "\n")
		}
		if v.ImpactSummary != nil {
			s := v.ImpactSummary
			fmt.Fprintf(&b, "impact: ran=%d reused=%d total=%d\n", s.Ran, s.Reused, s.Total)
			if len(s.Units) > 0 {
				b.WriteString("impact_units: " + strings.Join(s.Units, ", ") + "\n")
			}
			if len(s.Triggers) > 0 {
				b.WriteString("impact_triggers: " + strings.Join(s.Triggers, ", ") + "\n")
			}
		}
		if len(v.SkippedModules) > 0 {
			b.WriteString("skipped_modules: " + formatSkippedModules(v.SkippedModules) + "\n")
		}
	}
	b.WriteString("acceptance: " + v.acceptanceCompact() + "\n")
	renderCLIEventsText(&b, v.CLIEvents)
	return b.String()
}

// RenderMarkdown renders the PR-pasteable Markdown form of the same facts.
func (v View) RenderMarkdown() string {
	var b strings.Builder
	b.WriteString("## dfs-cli receipt\n\n")
	b.WriteString("> Read-only export. It does not run tests, refresh timestamps, or issue a receipt, and it does not replace CI or independent verification.\n\n")
	b.WriteString("| field | value |\n| --- | --- |\n")
	row := func(name, value string) {
		value = html.EscapeString(value)
		value = strings.NewReplacer("\\", "\\\\", "|", "\\|", "[", "\\[", "]", "\\]", "`", "\\`", "*", "\\*", "_", "\\_").Replace(value)
		value = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, value)
		b.WriteString("| " + name + " | " + value + " |\n")
	}
	worktree := v.Worktree
	if v.Head != "" {
		worktree += " @ HEAD " + v.Head
	}
	if v.TreeSkipped {
		worktree += " / tree not checked (--no-tree)"
	} else {
		worktree += " / tree " + v.CurrentTree
	}
	row("worktree", worktree)
	row("scope", v.scopeText())
	if v.Runner != "" {
		row("runner", v.Runner)
	}
	if v.TreeHash != "" {
		row("receipt tree", v.TreeHash)
	}
	if v.BaselineTree != "" {
		row("baseline tree", v.BaselineTree)
	}
	row("status", v.statusText())
	row("verified at", v.VerifiedAt)
	row("source", v.sourceText())
	if v.ImpactSummary != nil {
		s := v.ImpactSummary
		row("impact summary", fmt.Sprintf("ran=%d reused=%d total=%d", s.Ran, s.Reused, s.Total))
		if len(s.Units) > 0 || len(s.Triggers) > 0 {
			row("impact details", fmt.Sprintf("%d unit(s), %d trigger(s) (names omitted)", len(s.Units), len(s.Triggers)))
		}
	}
	if len(v.SkippedModules) > 0 {
		row("skipped modules", formatSkippedModules(v.SkippedModules))
	}
	if v.AcceptanceVerified {
		row("command", "verified by acceptance key (arguments omitted)")
	} else if v.CommandKnown {
		row("command", "recorded (arguments omitted)")
	} else {
		row("command", "unknown — legacy receipt does not record the command")
	}
	if v.ConfigCommand != "" {
		row("command configured now", "configured (arguments omitted)")
	}
	row("stop evidence", v.StopEvidence)
	row("independent acceptance", v.AcceptanceNote)
	b.WriteString("\nA targeted pass is not a full receipt, and a Stop pass is not independent acceptance. Command arguments are omitted; review worktree/scope labels before sharing.\n")
	return b.String()
}
