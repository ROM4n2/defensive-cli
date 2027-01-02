package run

import (
	"fmt"
	"strings"
)

const (
	maxInspectImpactTextUnits = 20
	maxInspectImpactJSONUnits = 200
)

type inspectImpactUnitJSON struct {
	ID        string `json:"id"`
	ModuleDir string `json:"module_dir"`
	Action    string `json:"action"` // "execute" | "reuse" | "candidate"
	Cacheable bool   `json:"cacheable"`
	Reason    string `json:"reason"`
}

type inspectSkippedModuleJSON struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type inspectImpactJSONPayload struct {
	SchemaVersion       int                        `json:"schema_version"`
	ReadOnly            bool                       `json:"read_only"`
	Advisory            bool                       `json:"advisory"`
	Adapter             string                     `json:"adapter"`
	Mode                string                     `json:"mode"`
	Decision            string                     `json:"decision"`
	BaselineSource      string                     `json:"baseline_source"`
	BaselineTree        string                     `json:"baseline_tree"`
	CurrentTree         string                     `json:"current_tree"`
	Modules             []string                   `json:"modules"`
	SkippedModules      []inspectSkippedModuleJSON `json:"skipped_modules,omitempty"`
	ChangedFilesCount   int                        `json:"changed_files_count"`
	TotalTestable       int                     `json:"total_testable"`
	SelectedCount       int                     `json:"selected_count"`
	RunCount            int                     `json:"run_count"`
	ReuseCount          int                     `json:"reuse_count"`
	MatchedTriggers     []string                `json:"matched_triggers"`
	Units               []inspectImpactUnitJSON `json:"units"`
	UnitsTruncated      bool                    `json:"units_truncated"`
	FallbackReason      string                  `json:"fallback_reason"`
	ChangedEnvKeys      []string                `json:"changed_env_keys"`
	RemovedEnvKeysCount int                     `json:"removed_env_keys_count"`
}

func inspectImpactPlanLabel(adapter string) string {
	switch adapter {
	case "go":
		return "Go"
	case "pytest":
		return "Python (pytest)"
	case "vitest":
		return "Node (vitest)"
	case "jest":
		return "Node (jest)"
	default:
		return "Impact"
	}
}

func formatInspectSkippedModules(mods []inspectSkippedModuleJSON) string {
	parts := make([]string, len(mods))
	for i, mod := range mods {
		parts[i] = sanitizeImpactText(mod.Path) + " (" + sanitizeImpactText(mod.Reason) + ")"
	}
	return strings.Join(parts, ", ")
}

// InspectImpact computes the read-only impact preview using the same selection
// logic as `dfs-cli run` when an impact baseline exists, or falls back to the
// legacy shadow candidate report for Go repositories without a baseline.
func InspectImpact(options Options) InspectResult {
	report, errRes, ok := evaluateImpactInspect(options)
	if !ok {
		return errRes
	}
	label := inspectImpactPlanLabel(report.Adapter)
	switch report.Decision {
	case "impact":
		lines := []string{
			fmt.Sprintf("%s impact plan: IMPACT %d/%d (run=%d, reuse=%d; advisory only; no tests or receipt).",
				label, report.SelectedCount, report.TotalTestable, report.RunCount, report.ReuseCount),
			fmt.Sprintf("Baseline: %s -> current %s (mode=%s, modules=%s).",
				report.BaselineTree, report.CurrentTree, report.Mode, strings.Join(report.Modules, ", ")),
		}
		if len(report.SkippedModules) > 0 {
			lines = append(lines, "Skipped modules: "+formatInspectSkippedModules(report.SkippedModules))
		}
		if len(report.MatchedTriggers) > 0 {
			lines = append(lines, "Matched triggers: "+strings.Join(report.MatchedTriggers, ", "))
		}
		for i, u := range report.Units {
			if i == maxInspectImpactTextUnits {
				lines = append(lines, fmt.Sprintf("... %d more selected units", len(report.Units)-i))
				break
			}
			label := fmt.Sprintf("%q", u.ID)
			if len(u.ID) > 128 {
				label = "(long package name omitted)"
			}
			lines = append(lines, fmt.Sprintf("  %s [module=%s, action=%s, reason=%s]", label, u.ModuleDir, u.Action, u.Reason))
		}
		return InspectResult{
			Lines:  lines,
			Action: "run bare `dfs-cli run` to execute the verified impact plan and issue a receipt.",
		}
	case "reuse_full":
		lines := []string{
			fmt.Sprintf("%s impact plan: REUSE_FULL (advisory only; no tests or receipt).", label),
			fmt.Sprintf("Baseline: %s -> current %s (mode=%s, modules=%s).",
				report.BaselineTree, report.CurrentTree, report.Mode, strings.Join(report.Modules, ", ")),
		}
		if len(report.SkippedModules) > 0 {
			lines = append(lines, "Skipped modules: "+formatInspectSkippedModules(report.SkippedModules))
		}
		return InspectResult{
			Lines:  lines,
			Action: "run bare `dfs-cli run` to reuse the verified full-suite cache and issue a receipt.",
		}
	default:
		lines := []string{fmt.Sprintf("%s impact plan: FULL (advisory only; no tests or receipt).", label)}
		if report.BaselineSource == "receipt_only" && len(report.Units) > 0 {
			lines = append(lines, fmt.Sprintf("Current reverse-import candidates: %d (from %d changed files).", len(report.Units), report.ChangedFilesCount))
			for i, u := range report.Units {
				if i == maxInspectImpactTextUnits {
					lines = append(lines, fmt.Sprintf("... %d more candidates", len(report.Units)-i))
					break
				}
				if len(u.ID) <= 128 {
					lines = append(lines, fmt.Sprintf("  %q", u.ID))
				} else {
					lines = append(lines, "  (long package name omitted)")
				}
			}
		} else if report.BaselineSource == "impact_baseline" && report.BaselineTree != "" {
			if report.CurrentTree != "" {
				lines = append(lines, fmt.Sprintf("Baseline: %s -> current %s (mode=%s, modules=%s).",
					report.BaselineTree, report.CurrentTree, report.Mode, strings.Join(report.Modules, ", ")))
			} else {
				lines = append(lines, fmt.Sprintf("Baseline: %s (mode=%s, modules=%s).",
					report.BaselineTree, report.Mode, strings.Join(report.Modules, ", ")))
			}
		}
		if len(report.SkippedModules) > 0 {
			lines = append(lines, "Skipped modules: "+formatInspectSkippedModules(report.SkippedModules))
		}
		lines = append(lines, "Fallback: "+report.FallbackReason+".")
		if len(report.ChangedEnvKeys) > 0 {
			shown := report.ChangedEnvKeys
			suffix := ""
			if len(shown) > maxInspectImpactTextUnits {
				suffix = fmt.Sprintf(" ... %d more", len(shown)-maxInspectImpactTextUnits)
				shown = shown[:maxInspectImpactTextUnits]
			}
			lines = append(lines, "Changed env keys: "+strings.Join(shown, ", ")+" (values omitted)"+suffix)
		}
		if report.RemovedEnvKeysCount > 0 {
			lines = append(lines, fmt.Sprintf("Removed env keys: %d", report.RemovedEnvKeysCount))
		}
		if len(report.ChangedEnvKeys) > 0 || report.RemovedEnvKeysCount > 0 {
			lines = append(lines, "Hint: session-scoped keys (e.g. agent harness/terminal) bust the full-env baseline; declare [tests.cache].env_keys (optionally strict_env = true) to stabilize; see dfs-cli inspect --schema.")
		}
		return InspectResult{
			Lines:  lines,
			Action: "use the full test entry; candidates are research evidence, not coverage.",
		}
	}
}

// InspectImpactJSON returns the unified read-only Go impact preview as pretty
// JSON (schema_version=1). Strictly read-only and advisory.
func InspectImpactJSON(options Options) InspectResult {
	report, errRes, ok := evaluateImpactInspect(options)
	if !ok {
		return errRes
	}
	report.FallbackReason = sanitizeImpactText(report.FallbackReason)
	if len(report.Units) > maxInspectImpactJSONUnits {
		report.Units = report.Units[:maxInspectImpactJSONUnits]
		report.UnitsTruncated = true
	}
	encoded, err := encodeInspectJSON(report)
	if err != nil {
		return InspectResult{
			Reason:   "inspect --impact could not encode JSON output",
			Action:   "retry `dfs-cli inspect --impact --json` after verifying repository state.",
			ExitCode: 1,
		}
	}
	return InspectResult{JSON: encoded}
}
