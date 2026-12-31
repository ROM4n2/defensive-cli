package run

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/reuse"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func (o Options) autoMode() bool {
	return o.admission.AutoMode && !o.admission.Reviewed
}

// isColdAutoState reports a first-time auto-mode run with neither a baseline
// nor unit-cache file, where pre-test version probing cannot enable reuse or
// impact selection and should be deferred until after the full suite passes.
func isColdAutoState(gitDir string, options Options) bool {
	return options.autoMode() &&
		!isExistingRegularFile(storage.ImpactBaselinePath(gitDir)) &&
		!isExistingRegularFile(storage.UnitCachePath(gitDir))
}

func contextInterruptedResult(ctx context.Context, timeout time.Duration) Result {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return timeoutBlocked("", timeout, nil)
	}
	return blocked("run: canceled; no new receipt was issued.", "re-run `dfs-cli run` when ready.")
}

func buildAdmissionInput(root string, cfg config.Config, engineName string, acceptance bool, options Options) testplan.AdmissionInput {
	input := testplan.AdmissionInput{
		TestCommandExplicit: cfg.TestCommandExplicit,
		FastCommandSet:      len(cfg.FastCommand) > 0,
		Acceptance:          acceptance,
		HasTarget:           options.Target != nil,
		HasFilter:           options.Filter != "",
		EngineName:          engineName,
		ImpactMode:          cfg.Impact.Mode,
		ImpactEnabled:       cfg.Impact.Enabled,
		ImpactEnabledSet:    cfg.Impact.EnabledSet,
		ImpactAdapter:       cfg.Impact.Adapter,
		CacheConfigured:     cfg.Cache.Configured,
		ReuseFull:           cfg.ReuseFull,
		Resume:              cfg.Resume,
		ScopesEnabled:       cfg.Scopes.Configured,
		Fresh:               options.Fresh,
		CI:                  reuse.DisabledByCI(os.Environ()),
	}
	if facts, err := config.InspectRoot(root); err == nil {
		for _, proj := range facts.Projects {
			input.RootEngines = append(input.RootEngines, proj.Engine)
			if proj.Engine == "Python" {
				input.PythonRunner = proj.Runner
			}
		}
		input.ForeignMarkers = facts.ForeignMarkers
	}
	if nested, err := testplan.Discover(root); err == nil {
		input.Nested = nested
	}
	if engineName == "go" || containsFold(input.RootEngines, "go") {
		input.GoModuleCount = len(testplan.GoModuleDirs(root))
	}
	if containsFold(input.RootEngines, "node") {
		info := config.DetectNodeRunner(root)
		input.NodeRunner = info.Runner
		input.NodeAmbiguous = info.Ambiguous
	}
	return input
}

func containsFold(items []string, target string) bool {
	for _, item := range items {
		if strings.EqualFold(item, target) {
			return true
		}
	}
	return false
}

// checkAutoAdmissionBlock enforces Q1 Option A before fallback test-entry
// probing so root foreign manifests (e.g. Cargo.toml) or mixed/nested layouts
// emit an actionable configuration block on bare runs.
func checkAutoAdmissionBlock(root string, cfg config.Config, options Options) (Result, bool) {
	if options.Target != nil || options.Filter != "" || cfg.TestCommandExplicit || len(cfg.FastCommand) > 0 {
		return Result{}, false
	}
	dec := testplan.EvaluateAutoAdmission(buildAdmissionInput(root, cfg, "", false, options))
	if dec.Verdict != testplan.AdmissionBlockMixedOrNested {
		return Result{}, false
	}
	return blocked(dec.Reason, dec.Action), true
}

func runAdmittedImpact(ctx context.Context, root string, cfg config.Config, engineName string, acceptance bool, plan testplan.Plan, initialTree string, timeout time.Duration, deadline time.Time, invocations []invocation, options Options) (Result, bool) {
	if acceptance || options.Target != nil || options.Filter != "" || plan.Label != "all" {
		return Result{}, false
	}
	dec := testplan.EvaluateAutoAdmission(buildAdmissionInput(root, cfg, engineName, acceptance, options))
	options.admission = dec
	if dec.Verdict == testplan.AdmissionBlockMixedOrNested {
		return blocked(dec.Reason, dec.Action), true
	}
	shouldEnter := (cfg.Impact.IsReviewed() || dec.AutoMode || cfg.Cache.Configured) &&
		(isImpactEngine(engineName) || (cfg.Impact.IsReviewed() && cfg.Impact.Adapter != ""))
	if !shouldEnter {
		return Result{}, false
	}
	return runWithImpactAndCache(ctx, root, cfg, plan, initialTree, timeout, deadline, invocations, options)
}

func isVitestMajorAtLeast3(version string) bool {
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if v == "" {
		return false
	}
	majorText, _, _ := strings.Cut(v, ".")
	major, err := strconv.Atoi(majorText)
	return err == nil && major >= 3
}

func autoNodeAdapterReady(root, adapter string) bool {
	switch adapter {
	case "jest":
		_, _, ok, _ := resolveLocalNodeRunner(root, adapter)
		return ok
	case "vitest":
		_, _, ver, ok, _ := resolveLocalVitestNodeEntry(root)
		return ok && isVitestMajorAtLeast3(ver)
	default:
		return false
	}
}
