package run

import (
	"context"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/internal/git"
	"github.com/ROM4n2/defensive-cli/internal/process"
	"github.com/ROM4n2/defensive-cli/internal/receipt"
	"github.com/ROM4n2/defensive-cli/internal/storage"
	"github.com/ROM4n2/defensive-cli/internal/testplan"
)

// runStatsCollector accumulates privacy-safe phase timings, strategy, unit
// counts, and a whitelisted fallback category for one Run() invocation.
// All methods are nil-safe and never block or mutate dfs-cli-events.jsonl.
type runStatsCollector struct {
	start            time.Time
	phaseGitHash     time.Duration
	phaseProbe       time.Duration
	phaseSelect      time.Duration
	phaseExec        time.Duration
	strategy         string
	runner           string
	fallbackCategory string
	planned          int
	executed         int
	reused           int
	totalTestable    int
	unitsSet         bool
	outcomeOverride  string
	gitDir           string
	recorded         bool
}

func timedWorktreeTreeHash(stats *runStatsCollector, root string) (string, bool) {
	start := time.Now()
	hash, ok := git.WorktreeTreeHash(root)
	stats.addGitHash(start)
	return hash, ok
}

func timedProcessRun(ctx context.Context, stats *runStatsCollector, req process.Request, isProbe bool) (process.Result, error) {
	start := time.Now()
	proc, err := process.Run(ctx, req)
	if isProbe {
		stats.addProbe(start)
	} else {
		stats.addExec(start)
	}
	if err == nil {
		switch proc.Outcome {
		case process.OutcomeTimedOut:
			stats.setOutcome(storage.RunOutcomeTimedOut)
		case process.OutcomeCanceled:
			stats.setOutcome(storage.RunOutcomeCanceled)
		}
	}
	return proc, err
}

func newRunStatsCollector() *runStatsCollector {
	return &runStatsCollector{start: time.Now()}
}

func (c *runStatsCollector) setGitDir(gitDir string) {
	if c != nil && gitDir != "" {
		c.gitDir = gitDir
	}
}

func (c *runStatsCollector) addGitHash(start time.Time) {
	if c != nil && !start.IsZero() {
		if d := time.Since(start); d > 0 {
			c.phaseGitHash += d
		}
	}
}

func (c *runStatsCollector) addProbe(start time.Time) {
	if c != nil && !start.IsZero() {
		if d := time.Since(start); d > 0 {
			c.phaseProbe += d
		}
	}
}

func (c *runStatsCollector) addSelect(start time.Time) {
	if c != nil && !start.IsZero() {
		if d := time.Since(start); d > 0 {
			c.phaseSelect += d
		}
	}
}

func (c *runStatsCollector) addExec(start time.Time) {
	if c != nil && !start.IsZero() {
		if d := time.Since(start); d > 0 {
			c.phaseExec += d
		}
	}
}

func (c *runStatsCollector) setStrategy(strategy string) {
	if c != nil && storage.IsKnownRunStrategy(strategy) {
		c.strategy = strategy
	}
}

func (c *runStatsCollector) setRunner(runner string) {
	if c != nil && runner != "" {
		c.runner = runner
	}
}

func (c *runStatsCollector) setFallback(reason string) {
	if c == nil {
		return
	}
	if category := classifyFallbackReason(reason); category != "" {
		c.fallbackCategory = category
	}
}

func (c *runStatsCollector) setUnits(planned, executed, reused, totalTestable int) {
	if c == nil {
		return
	}
	c.planned = planned
	c.executed = executed
	c.reused = reused
	c.totalTestable = totalTestable
	c.unitsSet = true
}

func (c *runStatsCollector) setOutcome(outcome string) {
	if c != nil && storage.IsKnownRunOutcome(outcome) {
		c.outcomeOverride = outcome
	}
}

// finish persists one bounded entry synchronously (independent of any
// cancelled context) to <git-dir>/dfs-run-stats.json. Write errors are ignored
// so observability never blocks run or stop.
func (c *runStatsCollector) finish(root string, out *Result) {
	if c == nil || c.recorded || out == nil {
		return
	}
	c.recorded = true

	gitDir := c.gitDir
	if gitDir == "" && root != "" {
		if resolved, ok := git.Dir(root); ok {
			gitDir = resolved
		}
	}
	if gitDir == "" {
		return
	}

	runner := c.runner
	if runner == "" && out.Runner != "" {
		runner = out.Runner
	}
	if runner == "" {
		runner = "unknown"
	}

	strategy := c.resolveStrategy(*out)
	outcome := c.resolveOutcome(*out)

	planned, executed, reused, totalTestable := c.planned, c.executed, c.reused, c.totalTestable
	if !c.unitsSet && out.ImpactSummary != nil {
		executed = out.ImpactSummary.Ran
		reused = out.ImpactSummary.Reused
		totalTestable = out.ImpactSummary.Total
		planned = executed + reused
	}

	entry := storage.RunStatsEntry{
		TS:         time.Now().UTC().Format(time.RFC3339),
		Strategy:   strategy,
		Outcome:    outcome,
		Runner:     runner,
		DurationMS: time.Since(c.start).Milliseconds(),
		PhaseMS: storage.RunPhaseMS{
			GitHash: c.phaseGitHash.Milliseconds(),
			Probe:   c.phaseProbe.Milliseconds(),
			Select:  c.phaseSelect.Milliseconds(),
			Exec:    c.phaseExec.Milliseconds(),
		},
		Planned:          planned,
		Executed:         executed,
		Reused:           reused,
		TotalTestable:    totalTestable,
		FallbackCategory: c.fallbackCategory,
	}
	_ = storage.RecordRunStats(storage.RunStatsPath(gitDir), entry)
}

func (c *runStatsCollector) resolveStrategy(out Result) string {
	switch out.Kind {
	case KindTargeted:
		return storage.RunStrategyTargeted
	case KindVerifiedRepository:
		return storage.RunStrategyAcceptance
	case KindReused:
		if strings.HasPrefix(out.Scope, "impact:") {
			return storage.RunStrategyImpactReused
		}
		return storage.RunStrategyFullReused
	case KindVerified:
		if strings.HasPrefix(out.Scope, "impact:") {
			if out.Source == receipt.ProvenanceMixed {
				return storage.RunStrategyImpactMixed
			}
			return storage.RunStrategyImpactExecuted
		}
		if strings.HasPrefix(out.Scope, "scoped:") {
			if c.strategy == storage.RunStrategyScopedNoTests || out.Scope == testplan.DocsOnlyLabel {
				return storage.RunStrategyScopedNoTests
			}
			return storage.RunStrategyScopedExecuted
		}
		if out.Scope == "acceptance" {
			return storage.RunStrategyAcceptance
		}
		return storage.RunStrategyFullExecuted
	default:
		if c.strategy != "" {
			return c.strategy
		}
		return storage.RunStrategyFullExecuted
	}
}

func (c *runStatsCollector) resolveOutcome(out Result) string {
	if out.ExitCode == 0 {
		return storage.RunOutcomePassed
	}
	if c.outcomeOverride != "" {
		return c.outcomeOverride
	}
	lower := strings.ToLower(out.Reason)
	switch {
	case strings.Contains(lower, "canceled"):
		return storage.RunOutcomeCanceled
	case strings.Contains(lower, "soft timeout"), strings.Contains(lower, "timed out"):
		return storage.RunOutcomeTimedOut
	default:
		return storage.RunOutcomeBlocked
	}
}

// classifyFallbackReason maps any free-form fallback explanation strictly to
// one of the whitelisted enum keys so paths, env names, and raw strings never
// enter dfs-run-stats.json.
func classifyFallbackReason(reason string) string {
	trimmed := strings.ToLower(strings.TrimSpace(reason))
	if trimmed == "" {
		return ""
	}
	switch {
	case strings.Contains(trimmed, "missing or unreadable impact baseline"),
		strings.Contains(trimmed, "missing verified baseline"),
		strings.Contains(trimmed, "missing baseline"),
		strings.Contains(trimmed, "no verified receipt"),
		strings.Contains(trimmed, "previous receipt target"):
		return storage.FallbackMissingBaseline
	case strings.Contains(trimmed, "fresh run"):
		return storage.FallbackFreshFlag
	case strings.Contains(trimmed, "ci environment"):
		return storage.FallbackCIEnv
	case strings.Contains(trimmed, "env_keys policy changed"):
		return storage.FallbackPolicyChanged
	case strings.Contains(trimmed, "env changed"),
		strings.Contains(trimmed, "full-env policy"):
		return storage.FallbackEnvChanged
	case strings.Contains(trimmed, "test command changed"),
		strings.Contains(trimmed, "custom go test flags"):
		return storage.FallbackCommandChanged
	case strings.Contains(trimmed, "toolchain inputs changed"),
		strings.Contains(trimmed, "cannot probe"):
		return storage.FallbackToolsChanged
	case strings.Contains(trimmed, "mixed repository"),
		strings.Contains(trimmed, "multi-module"),
		strings.Contains(trimmed, "nested"):
		return storage.FallbackMixedOrNested
	case strings.Contains(trimmed, "shared path changed"):
		return storage.FallbackSharedPath
	case strings.Contains(trimmed, "deleted file"),
		strings.Contains(trimmed, "renamed/copied"):
		return storage.FallbackDeleteOrRename
	case strings.Contains(trimmed, "unowned"),
		strings.Contains(trimmed, "unmatched changed path"),
		strings.Contains(trimmed, "non-python file changed"):
		return storage.FallbackUnownedFile
	case strings.Contains(trimmed, "max_affected_ratio"),
		strings.Contains(trimmed, "exceeds"):
		return storage.FallbackRatioExceeded
	default:
		return storage.FallbackOther
	}
}
