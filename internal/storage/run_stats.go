package storage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/fsio"
)

const (
	RunStatsFileName  = "dfs-run-stats.json"
	RunStatsSchema    = 1
	RunStatsMaxBytes  = 64 * 1024
	RunStatsMaxRecent = 32

	RunOutcomePassed   = "passed"
	RunOutcomeBlocked  = "blocked"
	RunOutcomeCanceled = "canceled"
	RunOutcomeTimedOut = "timed_out"

	RunStrategyFullExecuted   = "full_executed"
	RunStrategyFullReused     = "full_reused"
	RunStrategyImpactExecuted = "impact_executed"
	RunStrategyImpactMixed    = "impact_mixed"
	RunStrategyImpactReused   = "impact_reused"
	RunStrategyScopedExecuted = "scoped_executed"
	RunStrategyScopedNoTests  = "scoped_no_tests"
	RunStrategyTargeted       = "targeted"
	RunStrategyAcceptance     = "acceptance"

	FallbackMissingBaseline = "missing_baseline"
	FallbackEnvChanged      = "env_changed"
	FallbackToolsChanged    = "tools_changed"
	FallbackCommandChanged  = "command_changed"
	FallbackPolicyChanged   = "policy_changed"
	FallbackSharedPath      = "shared_path"
	FallbackUnownedFile     = "unowned_file"
	FallbackDeleteOrRename  = "delete_or_rename"
	FallbackRatioExceeded   = "ratio_exceeded"
	FallbackMixedOrNested   = "mixed_or_nested"
	FallbackFreshFlag       = "fresh_flag"
	FallbackCIEnv           = "ci_env"
	FallbackOther           = "other"
)

var knownRunOutcomes = map[string]bool{
	RunOutcomePassed:   true,
	RunOutcomeBlocked:  true,
	RunOutcomeCanceled: true,
	RunOutcomeTimedOut: true,
}

var knownRunStrategies = map[string]bool{
	RunStrategyFullExecuted:   true,
	RunStrategyFullReused:     true,
	RunStrategyImpactExecuted: true,
	RunStrategyImpactMixed:    true,
	RunStrategyImpactReused:   true,
	RunStrategyScopedExecuted: true,
	RunStrategyScopedNoTests:  true,
	RunStrategyTargeted:       true,
	RunStrategyAcceptance:     true,
}

var knownFallbackCategories = map[string]bool{
	FallbackMissingBaseline: true,
	FallbackEnvChanged:      true,
	FallbackToolsChanged:    true,
	FallbackCommandChanged:  true,
	FallbackPolicyChanged:   true,
	FallbackSharedPath:      true,
	FallbackUnownedFile:     true,
	FallbackDeleteOrRename:  true,
	FallbackRatioExceeded:   true,
	FallbackMixedOrNested:   true,
	FallbackFreshFlag:       true,
	FallbackCIEnv:           true,
	FallbackOther:           true,
}

var knownStatsRunners = map[string]bool{
	"go":     true,
	"pytest": true,
	"vitest": true,
	"jest":   true,
	"node":   true,
	"scoped": true,
	"custom": true,
	"none":   true,
}

// RunStatsLoadStatus distinguishes absent, valid, and corrupt/oversize files
// so read-only inspectors can report status without mutating disk state.
type RunStatsLoadStatus int

const (
	RunStatsAbsent RunStatsLoadStatus = iota
	RunStatsOK
	RunStatsCorrupt
)

// RunPhaseMS records coarse monotonic phase durations in milliseconds.
type RunPhaseMS struct {
	GitHash int64 `json:"git_hash"`
	Probe   int64 `json:"probe"`
	Select  int64 `json:"select"`
	Exec    int64 `json:"exec"`
}

// RunStatsEntry records one privacy-safe, bounded run summary in the ring buffer.
// No env names/values, source snippets, raw argv, or file paths are permitted.
type RunStatsEntry struct {
	TS               string     `json:"ts"`
	Strategy         string     `json:"strategy"`
	Outcome          string     `json:"outcome"`
	Runner           string     `json:"runner"`
	DurationMS       int64      `json:"duration_ms"`
	PhaseMS          RunPhaseMS `json:"phase_ms"`
	Planned          int        `json:"planned"`
	Executed         int        `json:"executed"`
	Reused           int        `json:"reused"`
	TotalTestable    int        `json:"total_testable"`
	FallbackCategory string     `json:"fallback_category,omitempty"`
}

// RunStatsRecord stores cumulative counters and a bounded 32-entry ring buffer
// under <git-dir>/dfs-run-stats.json (Schema v1, hard cap 64 KiB).
type RunStatsRecord struct {
	Schema int `json:"schema"`

	TotalRuns int `json:"total_runs"`
	Passed    int `json:"passed"`
	Blocked   int `json:"blocked"`
	Canceled  int `json:"canceled"`
	TimedOut  int `json:"timed_out"`

	FullExecuted   int `json:"full_executed"`
	FullReused     int `json:"full_reused"`
	ImpactExecuted int `json:"impact_executed"`
	ImpactMixed    int `json:"impact_mixed"`
	ImpactReused   int `json:"impact_reused"`
	ScopedExecuted int `json:"scoped_executed"`
	ScopedNoTests  int `json:"scoped_no_tests"`
	Targeted       int `json:"targeted"`
	Acceptance     int `json:"acceptance"`

	FallbackCounts map[string]int `json:"fallback_counts"`

	UnitsPlannedTotal  int64 `json:"units_planned_total"`
	UnitsExecutedTotal int64 `json:"units_executed_total"`
	UnitsReusedTotal   int64 `json:"units_reused_total"`

	Recent []RunStatsEntry `json:"recent"`
}

// IsKnownFallbackCategory reports whether category is in the fixed whitelist.
func IsKnownFallbackCategory(category string) bool {
	return knownFallbackCategories[category]
}

// IsKnownRunStrategy reports whether strategy is in the fixed whitelist.
func IsKnownRunStrategy(strategy string) bool {
	return knownRunStrategies[strategy]
}

// IsKnownRunOutcome reports whether outcome is in the fixed whitelist.
func IsKnownRunOutcome(outcome string) bool {
	return knownRunOutcomes[outcome]
}

// RunStatsPath returns the bounded run statistics path inside gitDir.
func RunStatsPath(gitDir string) string {
	return filepath.Join(gitDir, RunStatsFileName)
}

func newRunStatsRecord() RunStatsRecord {
	return RunStatsRecord{
		Schema:         RunStatsSchema,
		FallbackCounts: map[string]int{},
		Recent:         []RunStatsEntry{},
	}
}

// LoadRunStats loads dfs-run-stats.json, returning an empty v1 record if the
// file is absent, unreadable, corrupt, wrong schema, or oversize.
func LoadRunStats(path string) RunStatsRecord {
	rec, _ := LoadRunStatsStatus(path)
	return rec
}

// LoadRunStatsStatus loads dfs-run-stats.json strictly read-only and reports
// whether it was absent, valid, or corrupt/oversize.
func LoadRunStatsStatus(path string) (RunStatsRecord, RunStatsLoadStatus) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return newRunStatsRecord(), RunStatsAbsent
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > RunStatsMaxBytes {
		return newRunStatsRecord(), RunStatsCorrupt
	}
	body, ok := readBoundedRegularFile(path, RunStatsMaxBytes)
	if !ok {
		return newRunStatsRecord(), RunStatsCorrupt
	}
	var rec RunStatsRecord
	if err := json.Unmarshal(body, &rec); err != nil {
		return newRunStatsRecord(), RunStatsCorrupt
	}
	if rec.Schema != RunStatsSchema {
		return newRunStatsRecord(), RunStatsCorrupt
	}
	if !validRunStatsCounters(&rec) {
		return newRunStatsRecord(), RunStatsCorrupt
	}
	cleanFallbacks := make(map[string]int, len(rec.FallbackCounts))
	for key, count := range rec.FallbackCounts {
		if knownFallbackCategories[key] && count > 0 {
			cleanFallbacks[key] = count
		}
	}
	rec.FallbackCounts = cleanFallbacks

	cleanRecent := make([]RunStatsEntry, 0, len(rec.Recent))
	for _, entry := range rec.Recent {
		sanitized, valid := sanitizeLoadedStatsEntry(entry)
		if valid {
			cleanRecent = append(cleanRecent, sanitized)
		}
	}
	if len(cleanRecent) > RunStatsMaxRecent {
		cleanRecent = cleanRecent[len(cleanRecent)-RunStatsMaxRecent:]
	}
	rec.Recent = cleanRecent
	return rec, RunStatsOK
}

// RecordRunStats atomically updates <git-dir>/dfs-run-stats.json with one
// sanitized, privacy-safe entry. Corrupt or oversize existing files are safely
// replaced with a fresh v1 record without failing the caller's gate.
func RecordRunStats(path string, entry RunStatsEntry) error {
	rec := LoadRunStats(path)
	normalized := normalizeStatsEntry(entry)

	rec.Schema = RunStatsSchema
	rec.TotalRuns++
	switch normalized.Outcome {
	case RunOutcomePassed:
		rec.Passed++
	case RunOutcomeCanceled:
		rec.Canceled++
	case RunOutcomeTimedOut:
		rec.TimedOut++
	default:
		rec.Blocked++
	}
	switch normalized.Strategy {
	case RunStrategyFullExecuted:
		rec.FullExecuted++
	case RunStrategyFullReused:
		rec.FullReused++
	case RunStrategyImpactExecuted:
		rec.ImpactExecuted++
	case RunStrategyImpactMixed:
		rec.ImpactMixed++
	case RunStrategyImpactReused:
		rec.ImpactReused++
	case RunStrategyScopedExecuted:
		rec.ScopedExecuted++
	case RunStrategyScopedNoTests:
		rec.ScopedNoTests++
	case RunStrategyTargeted:
		rec.Targeted++
	case RunStrategyAcceptance:
		rec.Acceptance++
	}
	if normalized.FallbackCategory != "" {
		rec.FallbackCounts[normalized.FallbackCategory]++
	}
	rec.UnitsPlannedTotal += int64(normalized.Planned)
	rec.UnitsExecutedTotal += int64(normalized.Executed)
	rec.UnitsReusedTotal += int64(normalized.Reused)

	rec.Recent = append(rec.Recent, normalized)
	if len(rec.Recent) > RunStatsMaxRecent {
		rec.Recent = rec.Recent[len(rec.Recent)-RunStatsMaxRecent:]
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	for {
		encoded, err := encodeRunStats(rec)
		if err != nil {
			return err
		}
		if len(encoded) <= RunStatsMaxBytes {
			return fsio.AtomicReplace(path, encoded)
		}
		if len(rec.Recent) == 0 {
			return fmt.Errorf("%s exceeds %d byte cap", RunStatsFileName, RunStatsMaxBytes)
		}
		rec.Recent = rec.Recent[1:]
	}
}

func encodeRunStats(rec RunStatsRecord) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(rec); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func validRunStatsCounters(rec *RunStatsRecord) bool {
	return rec.TotalRuns >= 0 &&
		rec.Passed >= 0 &&
		rec.Blocked >= 0 &&
		rec.Canceled >= 0 &&
		rec.TimedOut >= 0 &&
		rec.FullExecuted >= 0 &&
		rec.FullReused >= 0 &&
		rec.ImpactExecuted >= 0 &&
		rec.ImpactMixed >= 0 &&
		rec.ImpactReused >= 0 &&
		rec.ScopedExecuted >= 0 &&
		rec.ScopedNoTests >= 0 &&
		rec.Targeted >= 0 &&
		rec.Acceptance >= 0 &&
		rec.UnitsPlannedTotal >= 0 &&
		rec.UnitsExecutedTotal >= 0 &&
		rec.UnitsReusedTotal >= 0
}

func sanitizeLoadedStatsEntry(entry RunStatsEntry) (RunStatsEntry, bool) {
	if !knownRunStrategies[entry.Strategy] || !knownRunOutcomes[entry.Outcome] {
		return RunStatsEntry{}, false
	}
	if _, err := time.Parse(time.RFC3339Nano, entry.TS); err != nil {
		return RunStatsEntry{}, false
	}
	entry.Runner = normalizeStatsRunner(entry.Runner)
	if entry.FallbackCategory != "" && !knownFallbackCategories[entry.FallbackCategory] {
		entry.FallbackCategory = FallbackOther
	}
	entry.DurationMS = clampNonNegInt64(entry.DurationMS)
	entry.PhaseMS = RunPhaseMS{
		GitHash: clampNonNegInt64(entry.PhaseMS.GitHash),
		Probe:   clampNonNegInt64(entry.PhaseMS.Probe),
		Select:  clampNonNegInt64(entry.PhaseMS.Select),
		Exec:    clampNonNegInt64(entry.PhaseMS.Exec),
	}
	entry.Planned = clampNonNegInt(entry.Planned)
	entry.Executed = clampNonNegInt(entry.Executed)
	entry.Reused = clampNonNegInt(entry.Reused)
	entry.TotalTestable = clampNonNegInt(entry.TotalTestable)
	return entry, true
}

func normalizeStatsEntry(entry RunStatsEntry) RunStatsEntry {
	if _, err := time.Parse(time.RFC3339Nano, entry.TS); err != nil {
		entry.TS = time.Now().UTC().Format(time.RFC3339)
	}
	if !knownRunStrategies[entry.Strategy] {
		entry.Strategy = RunStrategyFullExecuted
	}
	if !knownRunOutcomes[entry.Outcome] {
		entry.Outcome = RunOutcomeBlocked
	}
	entry.Runner = normalizeStatsRunner(entry.Runner)
	if entry.FallbackCategory != "" && !knownFallbackCategories[entry.FallbackCategory] {
		entry.FallbackCategory = FallbackOther
	}
	entry.DurationMS = clampNonNegInt64(entry.DurationMS)
	entry.PhaseMS = RunPhaseMS{
		GitHash: clampNonNegInt64(entry.PhaseMS.GitHash),
		Probe:   clampNonNegInt64(entry.PhaseMS.Probe),
		Select:  clampNonNegInt64(entry.PhaseMS.Select),
		Exec:    clampNonNegInt64(entry.PhaseMS.Exec),
	}
	entry.Planned = clampNonNegInt(entry.Planned)
	entry.Executed = clampNonNegInt(entry.Executed)
	entry.Reused = clampNonNegInt(entry.Reused)
	entry.TotalTestable = clampNonNegInt(entry.TotalTestable)
	return entry
}

func normalizeStatsRunner(runner string) string {
	clean := strings.ToLower(strings.TrimSpace(runner))
	if knownStatsRunners[clean] {
		return clean
	}
	return "unknown"
}

func clampNonNegInt(value int) int {
	if value < 0 {
		return 0
	}
	return value
}

func clampNonNegInt64(value int64) int64 {
	if value < 0 {
		return 0
	}
	return value
}
