package run

import (
	"fmt"
	"sort"

	"github.com/ROM4n2/defensive-cli/internal/git"
	"github.com/ROM4n2/defensive-cli/internal/storage"
)

// InspectStats renders bounded local run observability metrics from
// <git-dir>/dfs-run-stats.json without loading or requiring .dfs.toml.
// It is strictly read-only, never mutates state/index/stats, and is not
// acceptance evidence.
func InspectStats(options Options) InspectResult {
	result := InspectResult{
		Action: "stats are read-only local diagnostics under <git-dir>/dfs-run-stats.json (not acceptance evidence; omitted from receipt --markdown).",
	}
	root := resolveRoot(options.ExplicitCwd)
	if root == "" || !git.IsInsideWorkTree(root) {
		result.Reason = "inspect --stats requires a Git worktree"
		result.Action = "run `dfs-cli inspect --stats` from inside a Git repository."
		result.ExitCode = 1
		return result
	}
	gitDir, ok := git.Dir(root)
	if !ok {
		result.Reason = "inspect --stats cannot resolve the git directory"
		result.Action = "run `dfs-cli inspect --stats` from inside a Git repository."
		result.ExitCode = 1
		return result
	}

	rec, status := storage.LoadRunStatsStatus(storage.RunStatsPath(gitDir))
	switch status {
	case storage.RunStatsAbsent:
		result.Lines = []string{
			"Run stats: none recorded (read-only diagnostic; not acceptance evidence).",
		}
		return result
	case storage.RunStatsCorrupt:
		result.Lines = []string{
			"Run stats: unreadable or oversize file ignored (read-only diagnostic; not acceptance evidence; next run will reset it).",
		}
		return result
	}

	reusedRuns := rec.FullReused + rec.ImpactReused
	impactRuns := rec.ImpactExecuted + rec.ImpactMixed + rec.ImpactReused
	reuseRate := pct(int64(reusedRuns), int64(rec.TotalRuns))
	impactRate := pct(int64(impactRuns), int64(rec.TotalRuns))
	unitReuseRate := pct(rec.UnitsReusedTotal, rec.UnitsPlannedTotal)

	lines := []string{
		fmt.Sprintf("Run stats (schema v%d, read-only diagnostic; not acceptance evidence):", rec.Schema),
		fmt.Sprintf("Totals: runs=%d passed=%d blocked=%d canceled=%d timed_out=%d",
			rec.TotalRuns, rec.Passed, rec.Blocked, rec.Canceled, rec.TimedOut),
		fmt.Sprintf("Rates: reuse=%s impact=%s unit_reuse=%s", reuseRate, impactRate, unitReuseRate),
		fmt.Sprintf("Strategies: full_executed=%d full_reused=%d impact_executed=%d impact_mixed=%d impact_reused=%d scoped_executed=%d scoped_no_tests=%d targeted=%d acceptance=%d",
			rec.FullExecuted, rec.FullReused,
			rec.ImpactExecuted, rec.ImpactMixed, rec.ImpactReused,
			rec.ScopedExecuted, rec.ScopedNoTests,
			rec.Targeted, rec.Acceptance),
		fmt.Sprintf("Units: planned=%d executed=%d reused=%d",
			rec.UnitsPlannedTotal, rec.UnitsExecutedTotal, rec.UnitsReusedTotal),
	}

	if len(rec.FallbackCounts) > 0 {
		keys := make([]string, 0, len(rec.FallbackCounts))
		for k := range rec.FallbackCounts {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := ""
		for i, k := range keys {
			if i > 0 {
				parts += " "
			}
			parts += fmt.Sprintf("%s=%d", k, rec.FallbackCounts[k])
		}
		lines = append(lines, "Fallbacks: "+parts)
	} else {
		lines = append(lines, "Fallbacks: none")
	}

	if len(rec.Recent) > 0 {
		lines = append(lines, fmt.Sprintf("Recent (%d/%d):", len(rec.Recent), storage.RunStatsMaxRecent))
		for _, entry := range rec.Recent {
			line := fmt.Sprintf("  - [%s] %s %s runner=%s total=%dms phase(git_hash=%dms probe=%dms select=%dms exec=%dms) units(p=%d e=%d r=%d t=%d)",
				entry.TS, entry.Strategy, entry.Outcome, entry.Runner, entry.DurationMS,
				entry.PhaseMS.GitHash, entry.PhaseMS.Probe, entry.PhaseMS.Select, entry.PhaseMS.Exec,
				entry.Planned, entry.Executed, entry.Reused, entry.TotalTestable)
			if entry.FallbackCategory != "" {
				line += " fallback=" + entry.FallbackCategory
			}
			lines = append(lines, line)
		}
	}
	result.Lines = lines
	return result
}

func pct(num, den int64) string {
	if den <= 0 {
		return "n/a"
	}
	return fmt.Sprintf("%.1f%%", float64(num)*100.0/float64(den))
}
