package run

import (
	"bytes"
	"encoding/json"

	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

// InspectJSONSchemaVersion identifies the structured output contract for
// `dfs-cli inspect --stats --json` and `dfs-cli inspect --events --json`.
const InspectJSONSchemaVersion = 1

type inspectStatsTotals struct {
	Runs     int `json:"runs"`
	Passed   int `json:"passed"`
	Blocked  int `json:"blocked"`
	Canceled int `json:"canceled"`
	TimedOut int `json:"timed_out"`
}

type inspectStatsRates struct {
	Reuse     *float64 `json:"reuse"`
	Impact    *float64 `json:"impact"`
	UnitReuse *float64 `json:"unit_reuse"`
}

type inspectStatsStrategies struct {
	FullExecuted   int `json:"full_executed"`
	FullReused     int `json:"full_reused"`
	ImpactExecuted int `json:"impact_executed"`
	ImpactMixed    int `json:"impact_mixed"`
	ImpactReused   int `json:"impact_reused"`
	ScopedExecuted int `json:"scoped_executed"`
	ScopedNoTests  int `json:"scoped_no_tests"`
	Targeted       int `json:"targeted"`
	Acceptance     int `json:"acceptance"`
}

type inspectStatsUnits struct {
	Planned  int64 `json:"planned"`
	Executed int64 `json:"executed"`
	Reused   int64 `json:"reused"`
}

type inspectStatsJSONPayload struct {
	SchemaVersion int                     `json:"schema_version"`
	ReadOnly      bool                    `json:"read_only"`
	Status        string                  `json:"status"`
	StatsSchema   int                     `json:"stats_schema"`
	MaxRecent     int                     `json:"max_recent"`
	Totals        inspectStatsTotals      `json:"totals"`
	Rates         inspectStatsRates       `json:"rates"`
	Strategies    inspectStatsStrategies  `json:"strategies"`
	Units         inspectStatsUnits       `json:"units"`
	Fallbacks     map[string]int          `json:"fallbacks"`
	Recent        []storage.RunStatsEntry `json:"recent"`
}

type inspectEventsJSONPayload struct {
	SchemaVersion int                `json:"schema_version"`
	ReadOnly      bool               `json:"read_only"`
	MaxEntries    int                `json:"max_entries"`
	Count         int                `json:"count"`
	Events        []storage.CLIEvent `json:"events"`
}

func resolveReadOnlyGitDir(explicitCwd, flagLabel string) (string, InspectResult, bool) {
	root := resolveRoot(explicitCwd)
	if root == "" || !git.IsInsideWorkTree(root) {
		return "", InspectResult{
			Reason:   "inspect " + flagLabel + " requires a Git worktree",
			Action:   "run `dfs-cli inspect " + flagLabel + "` from inside a Git repository.",
			ExitCode: 1,
		}, false
	}
	gitDir, ok := git.Dir(root)
	if !ok {
		return "", InspectResult{
			Reason:   "inspect " + flagLabel + " cannot resolve the git directory",
			Action:   "run `dfs-cli inspect " + flagLabel + "` from inside a Git repository.",
			ExitCode: 1,
		}, false
	}
	return gitDir, InspectResult{}, true
}

func encodeInspectJSON(payload any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(payload); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func ratioOrNil(num, den int64) *float64 {
	if den <= 0 {
		return nil
	}
	value := float64(num) / float64(den)
	return &value
}

// InspectStatsJSON returns bounded run observability metrics as pretty JSON
// without loading or requiring .dfs.toml. Strictly read-only.
func InspectStatsJSON(options Options) InspectResult {
	gitDir, errRes, ok := resolveReadOnlyGitDir(options.ExplicitCwd, "--stats")
	if !ok {
		return errRes
	}
	rec, status := storage.LoadRunStatsStatus(storage.RunStatsPath(gitDir))
	payload := inspectStatsJSONPayload{
		SchemaVersion: InspectJSONSchemaVersion,
		ReadOnly:      true,
		StatsSchema:   storage.RunStatsSchema,
		MaxRecent:     storage.RunStatsMaxRecent,
		Fallbacks:     map[string]int{},
		Recent:        []storage.RunStatsEntry{},
	}
	switch status {
	case storage.RunStatsAbsent:
		payload.Status = "absent"
	case storage.RunStatsCorrupt:
		payload.Status = "corrupt"
	default:
		payload.Status = "ok"
		reusedRuns := rec.FullReused + rec.ImpactReused
		impactRuns := rec.ImpactExecuted + rec.ImpactMixed + rec.ImpactReused
		payload.Totals = inspectStatsTotals{
			Runs:     rec.TotalRuns,
			Passed:   rec.Passed,
			Blocked:  rec.Blocked,
			Canceled: rec.Canceled,
			TimedOut: rec.TimedOut,
		}
		payload.Rates = inspectStatsRates{
			Reuse:     ratioOrNil(int64(reusedRuns), int64(rec.TotalRuns)),
			Impact:    ratioOrNil(int64(impactRuns), int64(rec.TotalRuns)),
			UnitReuse: ratioOrNil(rec.UnitsReusedTotal, rec.UnitsPlannedTotal),
		}
		payload.Strategies = inspectStatsStrategies{
			FullExecuted:   rec.FullExecuted,
			FullReused:     rec.FullReused,
			ImpactExecuted: rec.ImpactExecuted,
			ImpactMixed:    rec.ImpactMixed,
			ImpactReused:   rec.ImpactReused,
			ScopedExecuted: rec.ScopedExecuted,
			ScopedNoTests:  rec.ScopedNoTests,
			Targeted:       rec.Targeted,
			Acceptance:     rec.Acceptance,
		}
		payload.Units = inspectStatsUnits{
			Planned:  rec.UnitsPlannedTotal,
			Executed: rec.UnitsExecutedTotal,
			Reused:   rec.UnitsReusedTotal,
		}
		if len(rec.FallbackCounts) > 0 {
			for k, v := range rec.FallbackCounts {
				payload.Fallbacks[k] = v
			}
		}
		if len(rec.Recent) > 0 {
			payload.Recent = append(payload.Recent, rec.Recent...)
		}
	}
	encoded, err := encodeInspectJSON(payload)
	if err != nil {
		return InspectResult{
			Reason:   "inspect --stats could not encode JSON output",
			Action:   "retry `dfs-cli inspect --stats --json` after verifying repository state.",
			ExitCode: 1,
		}
	}
	return InspectResult{JSON: encoded}
}

// InspectEventsJSON returns bounded redacted local CLI friction events as
// pretty JSON without loading or requiring .dfs.toml. Strictly read-only.
func InspectEventsJSON(options Options) InspectResult {
	gitDir, errRes, ok := resolveReadOnlyGitDir(options.ExplicitCwd, "--events")
	if !ok {
		return errRes
	}
	events := storage.LoadCLIEvents(storage.CLIEventsPath(gitDir))
	if events == nil {
		events = []storage.CLIEvent{}
	}
	payload := inspectEventsJSONPayload{
		SchemaVersion: InspectJSONSchemaVersion,
		ReadOnly:      true,
		MaxEntries:    storage.CLIEventsMaxEntries,
		Count:         len(events),
		Events:        events,
	}
	encoded, err := encodeInspectJSON(payload)
	if err != nil {
		return InspectResult{
			Reason:   "inspect --events could not encode JSON output",
			Action:   "retry `dfs-cli inspect --events --json` after verifying repository state.",
			ExitCode: 1,
		}
	}
	return InspectResult{JSON: encoded}
}
