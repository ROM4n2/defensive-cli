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
	"encoding/hex"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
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
	ScopeImpact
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
	SourceMixed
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
	// contents. Both a fresh cacheable run and a reuse can have matching metadata;
	// this does not establish the actual source.
	HasLastPass        bool
	LastPassTree       string
	LastPassVerifiedAt string

	Source          string
	Runner          string
	RecordedCommand []string
	BaselineTree    string
	ImpactSummary   *ImpactSummary
	CLIEvents       []CLIEventSummary
}

// View is the classified, renderable form of a receipt.
type View struct {
	HasReceipt         bool
	Scope              ViewScope
	ScopeLabel         string
	Status             ViewStatus
	Source             ViewSource
	Runner             string
	CacheRecordMatches bool
	Worktree           string
	Head               string
	TreeHash           string
	CurrentTree        string
	VerifiedAt         string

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
	BaselineTree       string
	ImpactSummary      *ImpactSummary
	CLIEvents          []CLIEventSummary
}

func shortHash(value string) string {
	if value == "" {
		return ""
	}
	if len(value) != 40 && len(value) != 64 {
		return "unknown"
	}
	if _, err := hex.DecodeString(value); err != nil {
		return "unknown"
	}
	return value[:10]
}

func safeTimestamp(value string) string {
	if _, err := time.Parse(time.RFC3339Nano, value); err != nil {
		return "unknown"
	}
	return value
}

// isAbsolutePath recognizes POSIX, drive-rooted Windows and UNC paths regardless
// of the platform running the viewer. This is not a secret scanner or shell parser.
func isAbsolutePath(value string) bool {
	if strings.HasPrefix(value, "/") || strings.HasPrefix(value, "\\") || strings.HasPrefix(strings.ToLower(value), "file:") {
		return true
	}
	return len(value) >= 3 && ((value[0] >= 'A' && value[0] <= 'Z') || (value[0] >= 'a' && value[0] <= 'z')) &&
		value[1] == ':' && (value[2] == '/' || value[2] == '\\')
}

func sanitizeLabel(value string) string {
	if isAbsolutePath(value) {
		return "<absolute-path>"
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, value)
}

// Terminal argv is local diagnostic information, not safe-to-publish text.
// Obvious absolute path arguments and values are redacted across platforms;
// Markdown deliberately omits argv entirely.
func sanitizeCommand(argv []string) string {
	parts := make([]string, 0, len(argv))
	for _, arg := range argv {
		if isAbsolutePath(arg) {
			parts = append(parts, "<absolute-path>")
			continue
		}
		if name, value, found := strings.Cut(arg, "="); found && isAbsolutePath(value) {
			parts = append(parts, sanitizeLabel(name)+"=<absolute-path>")
			continue
		}
		parts = append(parts, sanitizeLabel(arg))
	}
	return strings.Join(parts, " ")
}

var scopeLabelRE = regexp.MustCompile(`^[a-zA-Z0-9_.-]+(,[a-zA-Z0-9_.-]+)*$`)
var impactLabelRE = regexp.MustCompile(`^(\d+)/(\d+)$`)

func scopeOf(target string) (ViewScope, string) {
	switch {
	case target == "all":
		return ScopeFull, "all"
	case target == "acceptance":
		return ScopeAcceptance, "acceptance"
	case strings.HasPrefix(target, "scoped:"):
		name := strings.TrimPrefix(target, "scoped:")
		if len(name) > 256 || !scopeLabelRE.MatchString(name) {
			return ScopeScoped, "scoped:unknown"
		}
		return ScopeScoped, "scoped:" + sanitizeLabel(name)
	case strings.HasPrefix(target, "impact:"):
		label := strings.TrimPrefix(target, "impact:")
		match := impactLabelRE.FindStringSubmatch(label)
		if match == nil {
			return ScopeImpact, "impact:unknown"
		}
		ran, ranErr := strconv.Atoi(match[1])
		total, totalErr := strconv.Atoi(match[2])
		if ranErr != nil || totalErr != nil || ran < 0 || total < 0 || ran > total {
			return ScopeImpact, "impact:unknown"
		}
		return ScopeImpact, "impact:" + strconv.Itoa(ran) + "/" + strconv.Itoa(total)
	case target == "":
		return ScopeUnknown, "unknown"
	default:
		return ScopeUnknown, "unknown"
	}
}

func sourceOf(value string) ViewSource {
	switch value {
	case ProvenanceExecuted:
		return SourceExecuted
	case ProvenanceReused:
		return SourceReused
	case ProvenanceMixed:
		return SourceMixed
	default:
		return SourceUnknown
	}
}

func sanitizeImpactSummary(summary *ImpactSummary) *ImpactSummary {
	if summary == nil {
		return nil
	}
	out := &ImpactSummary{
		Ran:    summary.Ran,
		Reused: summary.Reused,
		Total:  summary.Total,
	}
	if len(summary.Units) > 0 {
		out.Units = make([]string, len(summary.Units))
		for i, unit := range summary.Units {
			out.Units[i] = sanitizeLabel(unit)
		}
	}
	if len(summary.Triggers) > 0 {
		out.Triggers = make([]string, len(summary.Triggers))
		for i, trigger := range summary.Triggers {
			out.Triggers[i] = sanitizeLabel(trigger)
		}
	}
	return out
}

// Describe classifies a receipt against the current worktree. It never
// upgrades a scoped or targeted result into a full one.
func Describe(in ViewInput) View {
	view := View{
		HasReceipt:    in.HasReceipt && in.TreeHash != "",
		Worktree:      sanitizeLabel(in.Worktree),
		Head:          shortHash(in.Head),
		TreeHash:      shortHash(in.TreeHash),
		CurrentTree:   shortHash(in.CurrentTree),
		VerifiedAt:    safeTimestamp(in.VerifiedAt),
		ConfigCommand: sanitizeCommand(in.ConfigCommand),
		Runner:        sanitizeLabel(in.Runner),
		BaselineTree:  shortHash(in.BaselineTree),
		ImpactSummary: sanitizeImpactSummary(in.ImpactSummary),
		CLIEvents:     sanitizeCLIEvents(in.CLIEvents),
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
	view.Source = sourceOf(in.Source)
	if !in.CurrentTreeKnown || view.CurrentTree == "" || view.CurrentTree == "unknown" || view.TreeHash == "unknown" {
		view.Status = StatusUnknown
		view.Command = "unknown"
		view.StopEvidence = "unknown — current or recorded tree hash is unavailable or invalid"
		view.AcceptanceNote = "unknown — current or recorded tree hash is unavailable or invalid"
		return view
	}
	if in.TreeHash == in.CurrentTree {
		view.Status = StatusCurrent
	} else {
		view.Status = StatusExpired
	}
	switch view.Status {
	case StatusCurrent:
		view.CacheRecordMatches = view.Scope == ScopeFull && in.HasLastPass &&
			in.LastPassTree == in.CurrentTree && view.VerifiedAt != "unknown" &&
			in.LastPassVerifiedAt == in.VerifiedAt
		view.StopEvidence = "matches the current tree — this is receipt evidence only, not a Stop pass"
	case StatusExpired:
		view.StopEvidence = "expired — the worktree changed after this receipt was recorded; run bare `dfs-cli run` to re-verify"
	}
	if view.Scope == ScopeAcceptance && in.AcceptanceKeyMatches {
		view.AcceptanceVerified = true
		view.Command = sanitizeCommand(in.AcceptanceCommand)
		view.CommandKnown = true
		view.AcceptanceNote = "verified for the recorded tree — the acceptance key matches the configured acceptance command"
	} else if len(in.RecordedCommand) > 0 {
		view.Command = sanitizeCommand(in.RecordedCommand)
		view.CommandKnown = true
		if view.Scope == ScopeAcceptance {
			view.AcceptanceNote = "not verified — the acceptance key does not match the configured acceptance command"
		} else {
			view.AcceptanceNote = "not recorded"
		}
	} else {
		view.Command = "unknown"
		if view.Scope == ScopeAcceptance {
			view.AcceptanceNote = "not verified — the acceptance key does not match the configured acceptance command"
		} else {
			view.AcceptanceNote = "not recorded"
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
		if v.CacheRecordMatches && v.Source == SourceUnknown {
			meta += "; matching last-pass metadata"
		}
		fmt.Fprintf(&b, "receipt: %s (%s)\n", v.statusWord(), meta)
	}
	b.WriteString("worktree: " + v.Worktree)
	if v.Head != "" {
		b.WriteString(" @ HEAD " + v.Head)
	}
	b.WriteString(" / tree " + v.CurrentTree + "\n")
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
	worktree += " / tree " + v.CurrentTree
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
