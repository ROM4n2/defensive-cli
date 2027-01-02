package receipt

import (
	"bytes"
	"encoding/json"
)

// JSONSchemaVersion identifies the structured output contract for
// `dfs-cli receipt --json` / `--format json`.
const JSONSchemaVersion = 1

// JSONView is the machine-readable, redacted, read-only projection of a
// receipt View. Raw command arguments and impact unit/trigger names are
// intentionally omitted to match the Markdown exposure boundary.
type JSONView struct {
	SchemaVersion           int                `json:"schema_version"`
	ReadOnly                bool               `json:"read_only"`
	HasReceipt              bool               `json:"has_receipt"`
	Worktree                string             `json:"worktree"`
	Head                    string             `json:"head"`
	Tree                    string             `json:"tree"`
	TreeChecked             bool               `json:"tree_checked"`
	ReceiptTree             string             `json:"receipt_tree"`
	BaselineTree            string             `json:"baseline_tree"`
	Status                  string             `json:"status"`
	Scope                   string             `json:"scope"`
	ScopeLabel              string             `json:"scope_label"`
	Runner                  string             `json:"runner"`
	Source                  string             `json:"source"`
	VerifiedAt              string             `json:"verified_at"`
	CommandStatus           string             `json:"command_status"`
	ConfigCommandConfigured bool               `json:"config_command_configured"`
	StopEvidence            JSONStopEvidence   `json:"stop_evidence"`
	Acceptance              JSONAcceptance      `json:"acceptance"`
	ImpactSummary           *JSONImpactSummary  `json:"impact_summary"`
	SkippedModules          []JSONSkippedModule `json:"skipped_modules,omitempty"`
	CLINoticesCount         int                 `json:"cli_notices_count"`
}

// JSONSkippedModule reports one Go module excluded on the host platform.
type JSONSkippedModule struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// JSONStopEvidence explicitly separates tree-matching receipt standing from
// an actual Stop gate pass.
type JSONStopEvidence struct {
	Status             string `json:"status"`
	MatchesCurrentTree bool   `json:"matches_current_tree"`
	IsStopPass         bool   `json:"is_stop_pass"`
	Note               string `json:"note"`
}

// JSONAcceptance describes independent acceptance verification standing.
type JSONAcceptance struct {
	Status   string `json:"status"`
	Verified bool   `json:"verified"`
	Note     string `json:"note"`
}

// JSONImpactSummary reports redacted counts for an impact-selected receipt
// without exposing unit or trigger names.
type JSONImpactSummary struct {
	Ran           int `json:"ran"`
	Reused        int `json:"reused"`
	Total         int `json:"total"`
	UnitsCount    int `json:"units_count"`
	TriggersCount int `json:"triggers_count"`
}

// ToJSON converts a classified View into its redacted JSON contract struct.
func (v View) ToJSON() JSONView {
	var impact *JSONImpactSummary
	if v.ImpactSummary != nil {
		impact = &JSONImpactSummary{
			Ran:           v.ImpactSummary.Ran,
			Reused:        v.ImpactSummary.Reused,
			Total:         v.ImpactSummary.Total,
			UnitsCount:    len(v.ImpactSummary.Units),
			TriggersCount: len(v.ImpactSummary.Triggers),
		}
	}
	var skipped []JSONSkippedModule
	if len(v.SkippedModules) > 0 {
		skipped = make([]JSONSkippedModule, len(v.SkippedModules))
		for i, mod := range v.SkippedModules {
			skipped[i] = JSONSkippedModule{Path: mod.Path, Reason: mod.Reason}
		}
	}
	return JSONView{
		SchemaVersion:           JSONSchemaVersion,
		ReadOnly:                true,
		HasReceipt:              v.HasReceipt,
		Worktree:                v.Worktree,
		Head:                    v.Head,
		Tree:                    v.CurrentTree,
		TreeChecked:             v.TreeChecked,
		ReceiptTree:             v.TreeHash,
		BaselineTree:            v.BaselineTree,
		Status:                  v.statusKey(),
		Scope:                   v.scopeKey(),
		ScopeLabel:              v.ScopeLabel,
		Runner:                  v.Runner,
		Source:                  v.sourceWord(),
		VerifiedAt:              v.VerifiedAt,
		CommandStatus:           v.commandStatusKey(),
		ConfigCommandConfigured: v.ConfigCommand != "",
		StopEvidence: JSONStopEvidence{
			Status:             v.stopEvidenceKey(),
			MatchesCurrentTree: v.Status == StatusCurrent,
			IsStopPass:         false,
			Note:               v.StopEvidence,
		},
		Acceptance: JSONAcceptance{
			Status:   v.acceptanceKey(),
			Verified: v.AcceptanceVerified,
			Note:     v.AcceptanceNote,
		},
		ImpactSummary:   impact,
		SkippedModules:  skipped,
		CLINoticesCount: len(v.CLIEvents),
	}
}

// RenderJSON encodes ToJSON as pretty UTF-8 JSON without HTML escaping.
func (v View) RenderJSON() (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v.ToJSON()); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func (v View) statusKey() string {
	switch v.Status {
	case StatusNoEvidence:
		return "no_evidence"
	case StatusCurrent:
		return "current"
	case StatusExpired:
		return "expired"
	default:
		return "unknown"
	}
}

func (v View) scopeKey() string {
	switch v.Scope {
	case ScopeFull:
		return "full"
	case ScopeScoped:
		return "scoped"
	case ScopeImpact:
		return "impact"
	case ScopeAcceptance:
		return "acceptance"
	default:
		return "unknown"
	}
}

func (v View) commandStatusKey() string {
	switch {
	case v.AcceptanceVerified:
		return "verified_by_acceptance_key"
	case v.CommandKnown:
		return "recorded"
	default:
		return "unknown"
	}
}

func (v View) stopEvidenceKey() string {
	switch v.Status {
	case StatusCurrent:
		return "matches"
	case StatusExpired:
		return "expired"
	case StatusNoEvidence:
		return "no_evidence"
	default:
		return "unknown"
	}
}

func (v View) acceptanceKey() string {
	switch {
	case v.Status == StatusUnknown && (!v.TreeSkipped || v.TreeHash == "unknown"):
		return "unknown"
	case v.AcceptanceVerified:
		return "verified"
	case v.Scope == ScopeAcceptance:
		return "mismatch"
	case !v.HasReceipt:
		return "not_recorded"
	default:
		return "none"
	}
}
