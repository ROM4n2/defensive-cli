package run

import (
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/engine"
	"github.com/ROM4n2/defensive-cli/v5/internal/process"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func prepareScopeRecovery(options Options, root, gitDir string, plan testplan.Plan, deadline time.Time) Options {
	options.scopeRecovery = !options.Acceptance && options.Target == nil && plan.Label == "all" &&
		storage.ScopeBaselineInvalidated(gitDir)
	if !options.scopeRecovery {
		return options
	}
	// Re-establish the baseline by ordinary verification, not a second
	// selection or a different-tree full cache hit. Fresh leaves the existing
	// trusted-resume workflow available to complete its checkpointed suite.
	options.Fresh = true
	if !engine.IsGoTest(plan.Argv) {
		return options
	}
	// GOFLAGS may be persisted in Go's environment, not the process environment.
	// Probe once, within the existing deadline, rather than once per test shard.
	end := time.Now().Add(3 * time.Second)
	if !deadline.IsZero() && deadline.Before(end) {
		end = deadline
	}
	if env, ok := runJSONProbe(plan.Argv[0], []string{"env", "-json", "GOFLAGS"}, root, end); ok {
		if flags, ok := env["GOFLAGS"].(string); ok {
			options.scopeRecoveryGoFlags = &flags
		}
	}
	return options
}

// A full Go verification after a known failure must not restore a scope
// baseline from the native test-result cache. This does not alter test
// selection or the existing trusted shard-progress identity.
func scopeRecoveryTestCommand(options Options, argv []string) []string {
	argv = engine.TestCommand(argv)
	if options.scopeRecovery && options.scopeRecoveryGoFlags != nil {
		argv = engine.UncachedGoTestCommand(argv, *options.scopeRecoveryGoFlags)
	}
	return argv
}

func scopeRecoveryCacheFailure(options Options, proc process.Result) *Result {
	if !options.scopeRecovery || proc.ExitCode != 0 || !engine.IsGoTest(proc.Argv) {
		return nil
	}
	if fullImpactUsesNativeCache([]process.Result{proc}) {
		result := blockedWithTail(resultOutput(proc), "run: cached or incomplete Go test evidence cannot restore a scope baseline after failure.",
			"disable the Go test-result cache with -count=1 and re-run the full suite.")
		return &result
	}
	return nil
}
