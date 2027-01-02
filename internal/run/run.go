// Package run orchestrates the run workflow: resolve config/scope, snapshot, execute
// the engine, classify the outcome through receipt rules and persist the decision.
package run

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/engine"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/reuse"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

type Options struct {
	Context     context.Context
	ExplicitCwd string
	Target      *string
	Filter      string
	Timeout     time.Duration
	Acceptance  bool
	Discover    bool
	Fresh       bool
	Version     string
	OnProgress  func(ProgressEvent)
	store       progressStore

	previewPolicy        outputPolicy
	admission            testplan.AdmissionDecision
	worktreeChanges      []testplan.Change
	scopeRecovery        bool
	scopeRecoveryGoFlags *string
	stats                *runStatsCollector
	repoCtx              git.RepoContext
	snapshot             *git.WorktreeSnapshotSession
	testEnv              []string
	skippedModules       []receipt.SkippedModule
	hostOS               string
	hostArch             string
}

type Kind int

const (
	KindVerified Kind = iota
	KindTargeted
	KindBlocked
	KindVerifiedRepository
	KindReused
)

type ProgressKind int

const (
	ProgressResumeSkipped ProgressKind = iota
	ProgressShardPassed
	ProgressShardsCompleted
	ProgressShardsPending
	ProgressHeartbeat
)

// HeartbeatSignal classifies live progress heartbeats for rendering and telemetry.
type HeartbeatSignal int

const (
	HeartbeatAuto HeartbeatSignal = iota
	HeartbeatRoutine
	HeartbeatFailure
	HeartbeatPostExit
	HeartbeatWithheld
)

// ProgressEvent reports live run progress to the interaction layer.
type ProgressEvent struct {
	Kind       ProgressKind
	ShardID    string
	ShardIDs   []string
	Completed  int
	Total      int
	Argv       []string
	Elapsed    time.Duration
	Idle       time.Duration
	LastOutput string
	HasOutput  bool
	Signal     HeartbeatSignal
	MainExited bool
}

type Result struct {
	ExitCode           int
	Kind               Kind
	Tail               string
	Scope              string
	TreeHash           string
	Reason             string
	Action             string
	Notice             string
	DiagNote           string
	ImpactFallback     bool
	Source             string
	Runner             string
	BaselineTree       string
	ImpactSummary      *receipt.ImpactSummary
	SkippedModules     []receipt.SkippedModule
	Recovery           *Recovery
	LogSpill           *LogSpill
	ConfigUnknownKey   bool
	ProofSaved         int
	preservePriorProof bool
}

func blocked(reason, action string) Result {
	return Result{ExitCode: 1, Kind: KindBlocked, Reason: reason, Action: action}
}

func blockedWithTail(tail, reason, action string) Result {
	result := blocked(reason, action)
	result.Tail = tail
	return result
}

func resolveRoot(explicit string) string {
	return git.ResolveRoot(explicit)
}

func nowUTC() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05+00:00")
}

func formatTimeout(duration time.Duration) string {
	if duration > 0 && duration%time.Second == 0 {
		return fmt.Sprintf("%ds", int(duration/time.Second))
	}
	return duration.String()
}

func Run(options Options) (out Result) {
	repoCtx := git.ResolveRepoContext(options.ExplicitCwd)
	root := repoCtx.Root
	options.repoCtx = repoCtx
	stats := newRunStatsCollector()
	stats.setGitDir(repoCtx.GitDir)
	options.stats = stats
	defer func() { stats.finish(root, &out) }()
	cfg, err := config.Load(root)
	if err != nil {
		var cfgErr *config.ConfigError
		if errors.As(err, &cfgErr) {
			if cfgErr.UnknownKey {
				recordRunEventForRoot(root, storage.CLIEventConfigVersionMismatch, options.Version, cfgErr.Error())
			}
			res := blocked(
				"run: cannot load .dfs.toml — "+err.Error(),
				"fix .dfs.toml (run `dfs-cli inspect --schema` for valid keys), then re-run `dfs-cli run`.",
			)
			res.ConfigUnknownKey = cfgErr.UnknownKey
			return res
		}
		var unsupported *config.UnsupportedError
		action := "fix .dfs.toml so it parses, then re-run `dfs-cli run`."
		if errors.As(err, &unsupported) {
			action = config.CoverageGapAction
		}
		return blocked("run: "+err.Error(), action)
	}
	options.previewPolicy = newOutputPolicy(cfg)
	if !options.Acceptance && cfg.Cache.StrictEnv {
		options.testEnv = effectiveTestBaseEnv(cfg, os.Environ())
	}
	defer func() { finishRunOutput(root, options.previewPolicy, &out) }()
	if options.Acceptance && options.Target != nil {
		return blocked(
			"run: --acceptance cannot be combined with a target.",
			"run `dfs-cli run --acceptance` without a path.",
		)
	}

	base := root
	if options.ExplicitCwd != "" {
		base = testplan.TargetBase(options.ExplicitCwd, root)
	}

	var (
		plan             testplan.Plan
		targeted         bool
		acceptance       = options.Acceptance
		engineName       string
		invocations      []invocation
		flatCommand      []string
		effectiveCommand []string
		changes          []testplan.Change
	)
	if acceptance {
		if options.Filter != "" {
			return blocked("run: --filter cannot be combined with --acceptance.", "drop --filter for acceptance verification.")
		}
		if len(cfg.AcceptanceCommand) == 0 {
			return blocked(
				"run: no repository acceptance command is configured.",
				"configure `[tests] acceptance_command` in .dfs.toml.",
			)
		}
		stats.setStrategy(storage.RunStrategyAcceptance)
		plan = testplan.Plan{
			Argv:          append([]string(nil), cfg.AcceptanceCommand...),
			Label:         "--acceptance",
			RecordReceipt: true,
		}
		engineName = engine.For(plan.Argv)
	} else {
		if res, block := checkAutoAdmissionBlock(root, cfg, options); block {
			return res
		}
		if options.Target == nil && !cfg.TestCommandExplicit && len(cfg.FastCommand) == 0 && !config.HasRootMarker(root) {
			entry := testplan.FlatPytestEntry(
				root, os.Getenv("PYTEST_ADDOPTS"),
				func(files []string) bool { return git.VisibleFiles(root, files) },
			)
			if !entry.Found {
				return blocked("run: "+entry.Reason, entry.NextAction())
			}
			flatCommand = testplan.FlatPytestCommand(cfg.TestCommand)
		}
		if options.Target != nil && !cfg.TestCommandExplicit && len(cfg.FastCommand) == 0 && !config.HasRootMarker(root) {
			scoped, scopedErr := testplan.GoPlanTarget(root, *options.Target, base)
			if scopedErr == nil && testplan.IsScopedGoEntry(root, scoped.Label, scoped.ModuleDir) {
				cfg.TestCommand = []string{"go", "test", "./..."}
			}
		}
		engineName = engine.For(cfg.TestCommand)
		effectiveCommand = cfg.TestCommand
		if flatCommand != nil {
			effectiveCommand = flatCommand
		}
		entries, ok := git.StatusEntries(root)
		if !ok {
			entries = nil
		}
		changes = make([]testplan.Change, 0, len(entries))
		for _, entry := range entries {
			changes = append(changes, testplan.Change{Code: entry.Code, Rel: entry.Rel})
		}
		options.worktreeChanges = changes
		plan, err = testplan.BuildPlan(testplan.BuildRequest{
			Root:        root,
			TestCommand: cfg.TestCommand,
			FastCommand: cfg.FastCommand,
			EngineName:  engineName,
			Target:      options.Target,
			Filter:      options.Filter,
			Base:        base,
			Changed:     changes,
			FileExists: func(rel string) bool {
				info, statErr := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
				return statErr == nil && info.Mode().IsRegular()
			},
			FlatCommand: flatCommand,
		})
		if err != nil {
			var typed *testplan.TargetError
			if errors.As(err, &typed) {
				return blocked("run: "+typed.Message, typed.Hint)
			}
			return blocked("run: "+err.Error(), "pass a path that exists in the repo.")
		}
		targeted = !plan.RecordReceipt
		if targeted {
			stats.setStrategy(storage.RunStrategyTargeted)
		}
		if options.Filter != "" {
			filtered, filterFailure := applyRunFilter(root, engineName, plan.Argv, options.Filter)
			if filterFailure != nil {
				return *filterFailure
			}
			plan.Argv = filtered
		}
		if options.Target == nil && engineName != "go" && len(cfg.GoModules) > 0 {
			return blocked("run: [tests.go_modules] requires a Go test command.", "remove [[tests.go_modules]] or configure a Go [tests].command in .dfs.toml.")
		}
		if options.Target == nil && (len(cfg.FastCommand) == 0 || options.Filter != "") && engineName == "go" {
			var modFail *Result
			invocations, options.skippedModules, modFail = goModuleInvocationsWithOptions(root, plan.Argv, cfg, options)
			if modFail != nil {
				return *modFail
			}
		}
	}
	if len(invocations) == 0 {
		invocations = []invocation{{Argv: plan.Argv}}
	}

	gitDir, lock, failure := lockRunReceiptWithGitDir(root, repoCtx.GitDir, targeted)
	if failure != nil {
		return *failure
	}
	defer lock.Close()
	options.repoCtx.GitDir = gitDir
	snapshot := git.NewWorktreeSnapshotSessionWithGitDir(root, gitDir)
	defer snapshot.Close()
	options.snapshot = snapshot
	stats.setGitDir(gitDir)
	stats.setRunner(runnerNameFor(engineName))
	defer func() { stats.finish(root, &out) }()
	initialTree, ok := timedWorktreeTreeHashWithSession(stats, root, snapshot)
	if !ok {
		return blocked(
			"run: cannot compute the worktree tree hash.",
			"check that `git add -A` / `git write-tree` work in this repo.",
		)
	}

	timeout := options.Timeout
	if timeout <= 0 && cfg.RunTimeoutS > 0 {
		timeout = time.Duration(cfg.RunTimeoutS) * time.Second
	}
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}
	ctx := options.Context
	if ctx == nil {
		ctx = context.Background()
	}
	options = prepareScopeRecovery(options, root, gitDir, plan, deadline)
	resumeEligible := options.Filter == "" && reuse.ResumeEligible(cfg.Resume, acceptance, options.Target, engineName, plan.Label, len(cfg.FastCommand) > 0)
	attempt, failure := beginAttempt(gitDir, initialTree, plan.Argv, acceptance)
	if failure != nil {
		return *failure
	}
	out = blocked("run: interrupted before receipt settlement.", "re-run `dfs-cli run`.")
	if len(options.skippedModules) > 0 {
		defer func() {
			if len(out.SkippedModules) == 0 {
				out.SkippedModules = options.skippedModules
			}
		}()
	}
	defer func() { finishAttempt(gitDir, attempt, &out) }()
	scopedFallback := ""
	if result, handled, fallback := runScoped(ctx, options, root, cfg, initialTree, timeout, deadline); handled {
		return result
	} else if fallback != "" {
		scopedFallback = fallback
	}
	if result, handled := runAdmittedImpact(ctx, root, cfg, engineName, acceptance, plan, initialTree, timeout, deadline, invocations, options); handled {
		return result
	}
	if scopedFallback != "" {
		defer func() {
			out.Notice = scopedFallback
			if out.Kind != KindReused {
				stats.setFallback(scopedFallback)
			}
		}()
	}
	invocationName := runInvocationName(options, plan.Label)

	if !acceptance && options.Target == nil && options.Filter == "" && plan.Label == "all" && engineName == "go" && cfg.ReuseFull {
		if result, handled := runWithLocalReuse(ctx, root, cfg, plan, initialTree, timeout, deadline, invocations, options); handled {
			return result
		}
	}
	if resumeEligible {
		if failure := markResumeAttempt(gitDir, &attempt); failure != nil {
			return *failure
		}
		return runWithResume(ctx, root, cfg, plan, initialTree, timeout, deadline, engineName, effectiveCommand, changes, options)
	}
	var targetedProof targetedGoProofPlan
	var targetedPyProof targetedPythonProofPlan
	if targeted {
		targetedProof, invocations = prepareTargetedGoProof(root, base, gitDir, cfg, engineName, acceptance, plan, options, deadline, invocations)
		if !targetedProof.eligible {
			targetedPyProof, invocations = prepareTargetedPythonProof(ctx, root, base, gitDir, initialTree, cfg, engineName, acceptance, plan, options, deadline, invocations)
		}
		defer cleanupTargetedPythonProof(&targetedPyProof)
	}
	results, failure := executeInvocations(ctx, root, invocations, timeout, deadline, options)
	if failure != nil {
		if targetedPyProof.eligible {
			return appendCacheInvalidationErr(*failure, persistFailureCache(gitDir, initialTree, targetedPyProof.fallbackUnits))
		}
		return *failure
	}

	combined, exitCode, failedModules := aggregateResults(results, invocations)
	emptyReason := runEvidence(results)
	if emptyReason != "" {
		action := "point the target at real tests; an empty run is not a pass."
		if acceptance {
			action = "configure a command that runs real checks; an empty run is not a pass."
		}
		res := blockedWithTail(combined, fmt.Sprintf("run: zero test cases executed — %s.", emptyReason), action)
		if targetedPyProof.eligible {
			return appendCacheInvalidationErr(res, persistFailureCache(gitDir, initialTree, failedPythonUnitsFromReport(root, targetedPyProof.reportPath, targetedPyProof.fallbackUnits)))
		}
		return res
	}
	if exitCode != 0 {
		var cacheErr error
		if targeted && engineName == "go" && len(results) > 0 {
			cacheErr = persistFailureCache(gitDir, initialTree, failedPackagesFromStream(results[0].Stdout, nil))
		} else if targetedPyProof.eligible {
			cacheErr = persistFailureCache(gitDir, initialTree, failedPythonUnitsFromReport(root, targetedPyProof.reportPath, targetedPyProof.fallbackUnits))
		}
		reason := fmt.Sprintf("run: `%s` exited %d.", strings.Join(plan.Argv, " "), exitCode)
		if len(failedModules) > 0 {
			reason = fmt.Sprintf("run: go test failed in module(s): %s (exit %d).", strings.Join(failedModules, ", "), exitCode)
		}
		res := blockedWithTail(
			combined,
			reason,
			fmt.Sprintf("fix the failure above, then re-run `%s`.", invocationName),
		)
		return appendCacheInvalidationErr(res, cacheErr)
	}

	var pendingProofs map[string]reuse.UnitProof
	if targeted && targetedProof.eligible {
		pendingProofs = buildTargetedGoProofs(ctx, root, cfg, initialTree, targetedProof, results, options)
	} else if targeted && targetedPyProof.eligible {
		pendingProofs = buildTargetedPythonProofs(root, cfg, initialTree, targetedPyProof, results)
	}
	finalTree, ok := timedWorktreeTreeHashWithSession(stats, root, snapshot)
	if !ok {
		return blockedWithTail(
			combined,
			"run: cannot compute the worktree tree hash.",
			"check that `git add -A` / `git write-tree` work in this repo.",
		)
	}

	verdict := receipt.Decide(0, "", targeted, initialTree, finalTree)
	switch verdict.Kind {
	case receipt.VerdictTreeChanged:
		return changedTreeResult(
			combined,
			"run: worktree changed while tests were running; no new receipt was issued.",
			fmt.Sprintf("stop concurrent edits or tracked output writes, then re-run `%s`.", invocationName),
		)
	case receipt.VerdictTargetedPass:
		proofSaved := persistTargetedUnitProofs(gitDir, pendingProofs)
		return Result{
			ExitCode: 0, Kind: KindTargeted, Tail: combined, Scope: plan.Label, TreeHash: initialTree,
			ProofSaved: proofSaved,
		}
	case receipt.VerdictRecordPass:
		accepted := ""
		target := plan.Label
		if acceptance {
			target = "acceptance"
			accepted = receipt.AcceptanceKey(initialTree, plan.Argv)
		}
		runner := runnerNameFor(engineName)
		if _, failure := recordPassEvidenceWithGitDir(gitDir, root, combined, receipt.PassEvidence{
			TreeHash:       initialTree,
			Target:         target,
			VerifiedAt:     nowUTC(),
			AcceptedKey:    accepted,
			Source:         receipt.ProvenanceExecuted,
			Runner:         runner,
			Command:        plan.Argv,
			SkippedModules: options.skippedModules,
		}); failure != nil {
			return *failure
		}
		kind := KindVerified
		scope := plan.Label
		if acceptance {
			kind = KindVerifiedRepository
			scope = "acceptance"
		}
		var diagNote string
		if !acceptance && options.Target == nil && options.Filter == "" && plan.Label == "all" {
			recordOutputSNRFallback(root, options.Version, engineName, combined)
			diagNote = checkUnmatchedDiffRunner(root, options.Version, engineName, changes)
		}
		return Result{
			ExitCode: 0, Kind: kind, Tail: combined, Scope: scope, TreeHash: initialTree,
			Source: receipt.ProvenanceExecuted, Runner: runner, DiagNote: diagNote,
			SkippedModules: options.skippedModules,
		}
	default:
		return blockedWithTail(combined, "run: unexpected receipt verdict.", "re-run `dfs-cli run`.")
	}
}
