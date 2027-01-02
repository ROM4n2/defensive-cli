package run

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/engine"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/process"
	"github.com/ROM4n2/defensive-cli/v5/internal/reuse"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

type targetedGoProofPlan struct {
	eligible    bool
	gitDir      string
	baseline    storage.ImpactBaselineRecord
	fingerprint string
	moduleLabel string
	moduleArg   string
	autoMode    bool
}

// prepareTargetedGoProof performs cheap pre-execution checks before running an
// explicit Go package target. When eligible, it forces fresh native `-json
// -count=1` execution (write-through) without altering receipt semantics.
// Any disqualifier returns eligible=false and leaves invocations untouched.
func prepareTargetedGoProof(root, base, gitDir string, cfg config.Config, engineName string, acceptance bool, plan testplan.Plan, options Options, deadline time.Time, invocations []invocation) (targetedGoProofPlan, []invocation) {
	if options.Target == nil || acceptance || options.Fresh || options.Filter != "" || plan.RecordReceipt {
		return targetedGoProofPlan{}, invocations
	}
	if engineName != "go" || !hasGoProjectRoot(root) || !engine.IsGoTest(cfg.TestCommand) || !reuse.FullGoCommand(cfg.TestCommand) || len(cfg.FastCommand) > 0 {
		return targetedGoProofPlan{}, invocations
	}
	if mode, _ := config.GoWorkEnvState(root); mode == config.GoWorkModeCustom {
		return targetedGoProofPlan{}, invocations
	}
	if reuse.DisabledByCI(os.Environ()) || len(invocations) != 1 {
		return targetedGoProofPlan{}, invocations
	}
	bareOpts := options
	bareOpts.Target = nil
	dec := testplan.EvaluateAutoAdmission(buildAdmissionInput(root, cfg, engineName, false, bareOpts))
	autoMode := dec.AutoMode && !dec.Reviewed
	if dec.Verdict == testplan.AdmissionBlockMixedOrNested || (!cfg.Impact.IsReviewed() && !autoMode) {
		return targetedGoProofPlan{}, invocations
	}
	gt, err := testplan.GoPlanTarget(root, *options.Target, base)
	if err != nil || gt.IsFile {
		return targetedGoProofPlan{}, invocations
	}
	if storage.ScopeBaselineInvalidated(gitDir) {
		return targetedGoProofPlan{}, invocations
	}
	baseline, baseOK := storage.LoadImpactBaseline(storage.ImpactBaselinePath(gitDir))
	if !baseOK || baseline.Tree == "" || baseline.Fingerprint == "" {
		return targetedGoProofPlan{}, invocations
	}
	cachePath := storage.UnitCachePath(gitDir)
	if isExistingRegularFile(cachePath) {
		if _, cacheOK := storage.LoadUnitCache(cachePath); !cacheOK {
			return targetedGoProofPlan{}, invocations
		}
	}
	resolvedRoot := git.ResolveAbs(root)
	resolvedMod := git.ResolveAbs(gt.ModuleDir)
	moduleLabel := ""
	if resolvedMod != resolvedRoot {
		rel, relErr := filepath.Rel(resolvedRoot, resolvedMod)
		if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return targetedGoProofPlan{}, invocations
		}
		moduleLabel = filepath.ToSlash(rel)
	}
	activeInvs, _, modFail := goModuleInvocationsWithOptions(root, cfg.TestCommand, cfg, options)
	if modFail != nil {
		return targetedGoProofPlan{}, invocations
	}
	isActiveMod := false
	for _, inv := range activeInvs {
		if inv.Label == moduleLabel {
			isActiveMod = true
			break
		}
	}
	if !isActiveMod {
		return targetedGoProofPlan{}, invocations
	}
	fullFresh := uncachedImpactInvocations(activeInvs)
	probeStart := time.Now()
	fp, _, fpOK := impactFingerprintWithSession(root, cfg, fullFresh, deadline, options.snapshot)
	options.stats.addProbe(probeStart)
	if !fpOK || fp != baseline.Fingerprint {
		return targetedGoProofPlan{}, invocations
	}
	updated := []invocation{{
		Argv:  engine.TestCommand(engine.UncachedGoTestCommand(invocations[0].Argv, "")),
		Label: moduleLabel,
	}}
	return targetedGoProofPlan{
		eligible:    true,
		gitDir:      gitDir,
		baseline:    baseline,
		fingerprint: fp,
		moduleLabel: moduleLabel,
		moduleArg:   gt.ModuleArg,
		autoMode:    autoMode,
	}, updated
}

// buildTargetedGoProofs runs strictly after tests pass with zero-failure exit.
// It probes only the target package closure, checks cacheability through the
// shared policy function, and computes UnitHashes identical to bare impact runs.
func buildTargetedGoProofs(ctx context.Context, root string, cfg config.Config, initialTree string, prep targetedGoProofPlan, results []process.Result, options Options) map[string]reuse.UnitProof {
	if !prep.eligible || len(results) != 1 {
		return nil
	}
	pkgEv, streamOK := engine.NativeGoPackageEvidence(results[0].Stdout)
	if !streamOK {
		return nil
	}
	hasCandidate := false
	for _, ev := range pkgEv {
		if ev.OK && !ev.Failed && !ev.Cached && ev.Passed > 0 {
			hasCandidate = true
			break
		}
	}
	if !hasCandidate {
		return nil
	}
	rawChanges, diffOK := git.DiffTreeStatus(root, prep.baseline.Tree, initialTree)
	if !diffOK || len(rawChanges) == 0 {
		return nil
	}
	changes := make([]testplan.TreeChange, len(rawChanges))
	changedSet := make(map[string]bool, len(rawChanges))
	for i, c := range rawChanges {
		changes[i] = testplan.TreeChange{Status: c.Status, Path: c.Path}
		changedSet[strings.ReplaceAll(c.Path, `\`, `/`)] = true
	}
	triggers := triggerRulesFromConfig(cfg.Impact.Triggers)
	if reason := testplan.GoImpactDeltaDisqualifier(changes, cfg.Scopes.SharedPaths, triggers); reason != "" {
		return nil
	}

	probeStart := time.Now()
	pkgs, probeReason, canceled := probeImpactPackagesForPatternCtx(ctx, root, prep.moduleLabel, prep.moduleArg)
	options.stats.addProbe(probeStart)
	if canceled || probeReason != "" {
		return nil
	}
	snap, _, snapOK := testplan.BuildGoGraphSnapshot(root, pkgs)
	if !snapOK {
		return nil
	}
	blobs, blobsOK := git.TreeBlobHashes(root, initialTree)
	if !blobsOK {
		return nil
	}

	cachePath := storage.UnitCachePath(prep.gitDir)
	cacheState := reuse.UnitCacheState{Schema: reuse.UnitCacheSchema}
	if rec, ok := storage.LoadUnitCache(cachePath); ok {
		cacheState = storageToReuseUnitCache(rec)
	} else if isExistingRegularFile(cachePath) {
		return nil
	}

	verifiedAt := nowUTC()
	proofs := make(map[string]reuse.UnitProof)
	for id, ev := range pkgEv {
		if !ev.OK || ev.Failed || ev.Cached || ev.Passed <= 0 {
			continue
		}
		node, exists := snap.Nodes[id]
		if !exists || !node.HasTests || node.ModuleDir != prep.moduleLabel {
			continue
		}
		if unitClosureHasDisqualifiedChange(id, snap, changedSet) {
			continue
		}
		policy := testplan.EvaluateGoUnitCachePolicy(testplan.GoUnitCachePolicyInput{
			UnitID:          id,
			Node:            node,
			Snap:            &snap,
			Triggers:        triggers,
			AlwaysRun:       cfg.Impact.AlwaysRun,
			LastFailedUnits: cacheState.LastFailedUnits,
			AutoMode:        prep.autoMode,
		})
		if !policy.Cacheable {
			continue
		}
		unit := testplan.SelectedUnit{
			ID:             id,
			ModuleDir:      node.ModuleDir,
			Argv:           testplan.GoUnitArgv(id, node.ModuleDir),
			Cacheable:      true,
			TreeBoundCache: policy.TreeBoundCache,
		}
		unitHash := impactUnitHash(unit, initialTree, snap, blobs)
		if unitHash == "" {
			continue
		}
		proofs[id] = reuse.UnitProof{
			BaselineTree: prep.baseline.Tree,
			Fingerprint:  prep.fingerprint,
			UnitHash:     unitHash,
			PassedCount:  ev.Passed,
			VerifiedAt:   verifiedAt,
		}
	}
	if len(proofs) == 0 {
		return nil
	}
	return proofs
}

func unitClosureHasDisqualifiedChange(unitID string, snap testplan.GoGraphSnapshot, changedSet map[string]bool) bool {
	visited := make(map[string]bool)
	queue := []string{unitID}
	for i := 0; i < len(queue); i++ {
		id := queue[i]
		if visited[id] {
			continue
		}
		node, ok := snap.Nodes[id]
		if !ok {
			continue
		}
		visited[id] = true
		if len(node.InvalidGoFiles) > 0 {
			return true
		}
		for _, list := range [][]string{node.CgoFiles, node.IgnoredGoFiles, node.InvalidGoFiles} {
			for _, f := range list {
				if changedSet[f] {
					return true
				}
			}
		}
		edgeLists := [][]string{node.Imports, node.Deps}
		if id == unitID {
			edgeLists = append(edgeLists, node.TestImports, node.XTestImports)
		}
		for _, list := range edgeLists {
			for _, dep := range list {
				if !visited[dep] {
					if _, exists := snap.Nodes[dep]; exists {
						queue = append(queue, dep)
					}
				}
			}
		}
	}
	return false
}

func persistTargetedUnitProofs(gitDir string, proofs map[string]reuse.UnitProof) int {
	if len(proofs) == 0 {
		return 0
	}
	cachePath := storage.UnitCachePath(gitDir)
	state := reuse.UnitCacheState{Schema: reuse.UnitCacheSchema}
	if rec, ok := storage.LoadUnitCache(cachePath); ok {
		state = storageToReuseUnitCache(rec)
	} else if isExistingRegularFile(cachePath) {
		return 0
	}
	saved := reuse.RecordTargetedUnitPasses(&state, proofs)
	if saved == 0 {
		return 0
	}
	if err := storage.SaveUnitCache(cachePath, reuseToStorageUnitCache(state)); err != nil {
		return 0
	}
	return saved
}
