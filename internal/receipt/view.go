// Read-only receipt viewing rules for issue #45.
//
// A receipt (dfs-state.json) records only a tree hash, a target label, a
// verification timestamp, a failure counter and an acceptance key. It does
// not record the command that produced it, per-check results, or the
// environment. This file therefore never invents those facts: anything the
// receipt does not store is shown as unknown, and the command that would run
// now is shown separately as the *current* configuration, never as the
// recorded command.
//
// This package performs no I/O: callers supply the facts and render the
// resulting View.
package receipt

import (
	"path/filepath"
	"strings"
)

// ViewScope is what the stored receipt actually covers. A targeted run
// writes no receipt at all, so a targeted pass can never appear here as a
// full receipt.
type ViewScope int

const (
	ScopeUnknown ViewScope = iota
	ScopeFull
	ScopeScoped
	ScopeAcceptance
)

// ViewStatus is the receipt's standing against the current worktree.
type ViewStatus int

const (
	StatusNoEvidence ViewStatus = iota
	StatusCurrent
	StatusExpired
	StatusUnknown
)

// ViewSource is where the recorded verification came from, when that can be
// told apart from the stored evidence alone.
type ViewSource int

const (
	SourceUnknown ViewSource = iota
	SourceExecuted
	SourceReused
)

// ViewInput is the complete set of facts a caller has read about a
// worktree. Nothing here is executed, refreshed or written.
type ViewInput struct {
	HasReceipt    bool
	TreeHash      string
	Target        string
	VerifiedAt    string
	AcceptanceKey string

	// CurrentTree is the worktree tree hash right now; CurrentTreeKnown is
	// false when it could not be computed.
	CurrentTree      string
	CurrentTreeKnown bool

	// Worktree is a short identifier for the worktree (for example a
	// directory base name plus HEAD), never an absolute path.
	Worktree string
	Head     string

	// ConfigCommand is the test command configured right now; it is not
	// the recorded command. AcceptanceCommand is the acceptance command
	// configured right now, if any.
	ConfigCommand     []string
	AcceptanceCommand []string
	// AcceptanceKeyMatches reports whether AcceptanceKey equals the key
	// computed from the receipt's own tree hash and AcceptanceCommand.
	AcceptanceKeyMatches bool

	// HasLastPass reports whether a dfs-run-last-pass.json record exists
	// for this worktree; LastPassTree and LastPassVerifiedAt are its
	// contents. A reuse hit re-records the original verification time,
	// which is what distinguishes it from a fresh execution.
	HasLastPass        bool
	LastPassTree       string
	LastPassVerifiedAt string
}

// View is the classified, renderable form of a receipt.
type View struct {
	Scope       ViewScope
	ScopeLabel  string
	Status      ViewStatus
	Source      ViewSource
	Worktree    string
	Head        string
	TreeHash    string
	CurrentTree string
	VerifiedAt  string

	// Command is the recorded command when it can be proven (acceptance
	// key match); otherwise it is the literal "unknown" marker and
	// CommandKnown is false.
	Command      string
	CommandKnown bool
	// ConfigCommand is the command configured right now, for reference.
	ConfigCommand string

	AcceptanceVerified bool
	StopEvidence       string
	AcceptanceNote     string
}

func shortHash(value string) string {
	if len(value) > 10 {
		return value[:10]
	}
	return value
}

// sanitizeCommand renders argv without absolute paths or environment
// values. Absolute path arguments are replaced, never printed.
func sanitizeCommand(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	parts := make([]string, 0, len(argv))
	for _, arg := range argv {
		if filepath.IsAbs(arg) {
			parts = append(parts, "<absolute-path>")
			continue
		}
		if name, _, found := strings.Cut(arg, "="); found && filepath.IsAbs(strings.TrimPrefix(arg, name+"=")) {
			parts = append(parts, name+"=<absolute-path>")
			continue
		}
		parts = append(parts, arg)
	}
	return strings.Join(parts, " ")
}

// sanitizeLabel drops absolute paths from a free-form label.
func sanitizeLabel(value string) string {
	if filepath.IsAbs(value) {
		return "<absolute-path>"
	}
	return value
}

func scopeOf(target string) (ViewScope, string) {
	switch {
	case target == "all":
		return ScopeFull, "all"
	case target == "acceptance":
		return ScopeAcceptance, "acceptance"
	case strings.HasPrefix(target, "scoped:"):
		name := strings.TrimPrefix(target, "scoped:")
		if name == "" {
			return ScopeScoped, "scoped:unknown"
		}
		return ScopeScoped, "scoped:" + sanitizeLabel(name)
	case target == "":
		return ScopeUnknown, "unknown"
	default:
		return ScopeUnknown, "unknown"
	}
}

// Describe classifies a receipt against the current worktree. It never
// upgrades a scoped or targeted result into a full one.
func Describe(in ViewInput) View {
	view := View{
		Worktree:      sanitizeLabel(in.Worktree),
		Head:          shortHash(in.Head),
		TreeHash:      shortHash(in.TreeHash),
		CurrentTree:   shortHash(in.CurrentTree),
		VerifiedAt:    in.VerifiedAt,
		ConfigCommand: sanitizeCommand(in.ConfigCommand),
	}
	if view.VerifiedAt == "" {
		view.VerifiedAt = "unknown"
	}
	if !in.HasReceipt || in.TreeHash == "" {
		view.Scope, view.ScopeLabel = ScopeUnknown, "unknown"
		view.Status = StatusNoEvidence
		view.Source = SourceUnknown
		view.Command = "unknown"
		view.StopEvidence = "no evidence — no receipt exists for this worktree; a targeted pass writes no receipt"
		view.AcceptanceNote = "not recorded — no receipt exists for this worktree"
		return view
	}
	view.Scope, view.ScopeLabel = scopeOf(in.Target)
	if !in.CurrentTreeKnown {
		view.Status = StatusUnknown
		view.Source = SourceUnknown
		view.Command = "unknown"
		view.StopEvidence = "unknown — the current worktree tree hash could not be computed"
		view.AcceptanceNote = "unknown — the current worktree tree hash could not be computed"
		return view
	}
	if in.TreeHash == in.CurrentTree {
		view.Status = StatusCurrent
	} else {
		view.Status = StatusExpired
	}
	switch view.Status {
	case StatusCurrent:
		if in.HasLastPass && in.LastPassTree == in.CurrentTree &&
			in.LastPassVerifiedAt != "" && in.LastPassVerifiedAt == in.VerifiedAt {
			view.Source = SourceReused
		} else if in.VerifiedAt != "" {
			view.Source = SourceExecuted
		}
		view.StopEvidence = "matches the current tree — this is receipt evidence only, not a Stop pass"
	case StatusExpired:
		view.Source = SourceUnknown
		view.StopEvidence = "expired — the worktree changed after this receipt was recorded; run bare `dfs-cli run` to re-verify"
	}
	if view.Scope == ScopeAcceptance && in.AcceptanceKeyMatches {
		view.AcceptanceVerified = true
		view.Command = sanitizeCommand(in.AcceptanceCommand)
		view.CommandKnown = true
		view.AcceptanceNote = "verified for the recorded tree — the acceptance key matches the configured acceptance command"
	} else {
		view.Command = "unknown"
		if view.Scope == ScopeAcceptance {
			view.AcceptanceNote = "not verified — the acceptance key does not match the configured acceptance command"
		} else {
			view.AcceptanceNote = "not recorded in this receipt — a Stop receipt is not independent acceptance"
		}
	}
	return view
}

func (v View) scopeText() string {
	switch v.Scope {
	case ScopeFull:
		return "full (all)"
	case ScopeScoped:
		return "scoped (" + v.ScopeLabel + ") — partial, not the full suite"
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
		return "unknown"
	}
}

func (v View) sourceText() string {
	switch v.Source {
	case SourceExecuted:
		return "executed — recorded by a run (no reuse record found)"
	case SourceReused:
		return "reused — local full-suite cache, not re-executed (original verification time kept)"
	default:
		return "unknown"
	}
}

// RenderText renders the terminal-readable summary.
func (v View) RenderText() string {
	var b strings.Builder
	b.WriteString("dfs-cli receipt (read-only — does not run tests, does not issue a receipt)\n")
	b.WriteString("worktree: " + v.Worktree)
	if v.Head != "" {
		b.WriteString(" @ HEAD " + v.Head)
	}
	b.WriteString(" / tree " + v.CurrentTree + "\n")
	b.WriteString("scope: " + v.scopeText() + "\n")
	b.WriteString("status: " + v.statusText() + "\n")
	b.WriteString("verified at: " + v.VerifiedAt + "\n")
	b.WriteString("source: " + v.sourceText() + "\n")
	if v.CommandKnown {
		b.WriteString("command: " + v.Command + " (verified by acceptance key)\n")
	} else {
		b.WriteString("command: unknown — receipts do not record the command\n")
	}
	if v.ConfigCommand != "" {
		b.WriteString("command configured now: " + v.ConfigCommand + "\n")
	}
	b.WriteString("stop evidence: " + v.StopEvidence + "\n")
	b.WriteString("independent acceptance: " + v.AcceptanceNote + "\n")
	b.WriteString("note: a targeted pass is not a full receipt, and a Stop pass is not independent acceptance.\n")
	b.WriteString("note: this export is read-only and does not replace CI or Flow independent verification.\n")
	return b.String()
}

// RenderMarkdown renders the PR-pasteable Markdown form of the same facts.
func (v View) RenderMarkdown() string {
	var b strings.Builder
	b.WriteString("## dfs-cli receipt\n\n")
	b.WriteString("> Read-only export. It does not run tests, refresh timestamps, or issue a receipt, and it does not replace CI or Flow independent verification.\n\n")
	b.WriteString("| field | value |\n| --- | --- |\n")
	row := func(name, value string) {
		value = strings.ReplaceAll(value, "|", "\\|")
		value = strings.ReplaceAll(value, "\n", " ")
		b.WriteString("| " + name + " | " + value + " |\n")
	}
	worktree := v.Worktree
	if v.Head != "" {
		worktree += " @ HEAD " + v.Head
	}
	worktree += " / tree " + v.CurrentTree
	row("worktree", worktree)
	row("scope", v.scopeText())
	row("status", v.statusText())
	row("verified at", v.VerifiedAt)
	row("source", v.sourceText())
	if v.CommandKnown {
		row("command", v.Command+" (verified by acceptance key)")
	} else {
		row("command", "unknown — receipts do not record the command")
	}
	if v.ConfigCommand != "" {
		row("command configured now", v.ConfigCommand)
	}
	row("stop evidence", v.StopEvidence)
	row("independent acceptance", v.AcceptanceNote)
	b.WriteString("\nA targeted pass is not a full receipt, and a Stop pass is not independent acceptance.\n")
	return b.String()
}
