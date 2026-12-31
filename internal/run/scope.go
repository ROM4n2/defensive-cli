package run

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/engine"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/process"
	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/reuse"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func scopeRulesFromConfig(rules []config.ScopeRule) []testplan.ScopeRule {
	converted := make([]testplan.ScopeRule, 0, len(rules))
	for _, rule := range rules {
		converted = append(converted, testplan.ScopeRule{
			Name:         rule.Name,
			Paths:        append([]string(nil), rule.Paths...),
			Command:      append([]string(nil), rule.Command...),
			AllowNoTests: rule.AllowNoTests,
		})
	}
	return converted
}

func scopeBaselineReason(previous storage.Record) string {
	if previous.TreeHash == "" {
		return "no verified receipt to scope from"
	}
	if previous.Target != "all" && !strings.HasPrefix(previous.Target, "scoped:") && !strings.HasPrefix(previous.Target, "impact:") {
		return fmt.Sprintf("previous receipt target %q is not all, scoped, or impact", previous.Target)
	}
	return ""
}

// runScoped handles opt-in scoped runs. It returns handled=false whenever scopes
// are inactive or must fail closed to the existing full-suite path, along with a
// one-line fallback reason for the interaction layer.
func runScoped(ctx context.Context, options Options, root string, cfg config.Config, initialTree string, timeout time.Duration, deadline time.Time) (Result, bool, string) {
	if !cfg.Scopes.Configured {
		return Result{}, false, ""
	}
	if options.Acceptance || options.Target != nil || options.Filter != "" || len(cfg.FastCommand) > 0 {
		return Result{}, false, ""
	}
	if options.scopeRecovery {
		options.stats.setFallback("previous ordinary attempt failed or was interrupted; full verification required before scoped selection")
		return Result{}, false, "previous ordinary attempt failed or was interrupted; full verification required before scoped selection"
	}
	if options.Fresh {
		options.stats.setFallback("fresh run bypasses scoped selection")
		return Result{}, false, "fresh run bypasses scoped selection"
	}
	if reuse.DisabledByCI(os.Environ()) {
		options.stats.setFallback("CI environment disables scoped selection")
		return Result{}, false, "CI environment disables scoped selection"
	}
	gitDir, ok := options.resolvedGitDir(root)
	if !ok {
		return Result{}, false, "cannot resolve the git directory for the scoped baseline"
	}
	if storage.ScopeBaselineInvalidated(gitDir) {
		options.stats.setFallback("previous ordinary attempt failed or was interrupted; full verification required before scoped selection")
		return Result{}, false, "previous ordinary attempt failed or was interrupted; full verification required before scoped selection"
	}
	previous := storage.Load(storage.StatePath(gitDir))
	if reason := scopeBaselineReason(previous); reason != "" {
		options.stats.setFallback(reason)
		return Result{}, false, reason
	}
	var paths []string
	if previous.TreeHash == initialTree {
		paths = []string{}
	} else {
		var diffOK bool
		paths, diffOK = git.DiffTreePaths(root, previous.TreeHash, initialTree)
		if !diffOK {
			return Result{}, false, "cannot diff the previous receipt tree against the worktree"
		}
	}
	selectStart := time.Now()
	decision := testplan.SelectScopes(testplan.ScopeInput{
		Configured:   true,
		AllowNoTests: cfg.Scopes.AllowNoTests,
		NoTestPaths:  append([]string(nil), cfg.Scopes.NoTestPaths...),
		SharedPaths:  append([]string(nil), cfg.Scopes.SharedPaths...),
		Rules:        scopeRulesFromConfig(cfg.Scopes.Rules),
		Changes:      paths,
		ChangeOK:     true,
	})
	options.stats.addSelect(selectStart)
	if !decision.Active || decision.Fallback {
		reason := decision.FallbackReason
		if reason == "" {
			reason = "scoped selection is inactive"
		}
		options.stats.setFallback(reason)
		return Result{}, false, reason
	}
	if decision.NoTestsAllowed || len(decision.Required) == 0 {
		options.stats.setStrategy(storage.RunStrategyScopedNoTests)
	} else {
		options.stats.setStrategy(storage.RunStrategyScopedExecuted)
	}

	invocations := make([]invocation, 0, len(decision.Required))
	for _, scope := range decision.Required {
		if len(scope.Command) == 0 {
			continue
		}
		invocations = append(invocations, invocation{Argv: append([]string(nil), scope.Command...), Label: scope.Name})
	}
	combined := ""
	if len(invocations) > 0 {
		results, failure := executeInvocations(ctx, root, invocations, timeout, deadline, options)
		if failure != nil {
			return *failure, true, ""
		}
		var exitCode int
		var failedScope string
		var failedArgv []string
		combined, exitCode, failedScope, failedArgv = aggregateScopedResults(results, invocations)
		for _, proc := range results {
			emptyReason := runEvidence([]process.Result{proc})
			if emptyReason != "" {
				return blockedWithTail(
					combined,
					fmt.Sprintf("run: zero test cases executed — %s.", emptyReason),
					"point the scoped command at real tests; an empty run is not a pass.",
				), true, ""
			}
		}
		if exitCode != 0 {
			reason := fmt.Sprintf("run: `%s` exited %d.", strings.Join(failedArgv, " "), exitCode)
			if failedScope != "" {
				reason = fmt.Sprintf("run: scoped suite '%s' exited %d.", failedScope, exitCode)
			}
			return blockedWithTail(combined, reason, "fix the failure above, then re-run `dfs-cli run`."), true, ""
		}
	}

	finalTree, ok := timedWorktreeTreeHashWithSession(options.stats, root, options.snapshot)
	if !ok {
		return blockedWithTail(
			combined,
			"run: cannot compute the worktree tree hash.",
			"check that `git add -A` / `git write-tree` work in this repo.",
		), true, ""
	}
	verdict := receipt.Decide(0, "", false, initialTree, finalTree)
	switch verdict.Kind {
	case receipt.VerdictTreeChanged:
		return changedTreeResult(
			combined,
			"run: worktree changed while tests were running; no new receipt was issued.",
			"stop concurrent edits or tracked output writes, then re-run `dfs-cli run`.",
		), true, ""
	case receipt.VerdictRecordPass:
		target := decision.Label
		runner := "scoped"
		cmd := []string{target}
		if len(invocations) > 0 {
			runner = runnerNameFor(engine.For(invocations[0].Argv))
			cmd = invocations[0].Argv
		}
		options.stats.setRunner(runner)
		options.stats.setUnits(len(invocations), len(invocations), 0, len(cfg.Scopes.Rules))
		if _, failure := recordPassEvidenceWithGitDir(gitDir, root, combined, receipt.PassEvidence{
			TreeHash:   initialTree,
			Target:     target,
			VerifiedAt: nowUTC(),
			Source:     receipt.ProvenanceExecuted,
			Runner:     runner,
			Command:    cmd,
		}); failure != nil {
			return *failure, true, ""
		}
		return Result{
			ExitCode: 0, Kind: KindVerified, Tail: combined, Scope: target, TreeHash: initialTree,
			Source: receipt.ProvenanceExecuted, Runner: runner,
		}, true, ""
	default:
		return blockedWithTail(combined, "run: unexpected receipt verdict.", "re-run `dfs-cli run`."), true, ""
	}
}

func aggregateScopedResults(results []process.Result, invocations []invocation) (string, int, string, []string) {
	if len(results) == 1 && len(invocations) == 1 {
		failedScope := ""
		if results[0].ExitCode != 0 {
			failedScope = invocations[0].Label
		}
		return resultOutput(results[0]), results[0].ExitCode, failedScope, invocations[0].Argv
	}
	var combined strings.Builder
	exitCode := 0
	failedScope := ""
	var failedArgv []string
	for index, proc := range results {
		label := invocations[index].Label
		if label == "" {
			label = "."
		}
		combined.WriteString("== scope " + label + " ==\n")
		combined.WriteString(displayStdout(proc))
		combined.WriteString(proc.Stderr)
		if proc.ExitCode != 0 && exitCode == 0 {
			exitCode = proc.ExitCode
			failedScope = invocations[index].Label
			failedArgv = invocations[index].Argv
		}
	}
	return combined.String(), exitCode, failedScope, failedArgv
}
