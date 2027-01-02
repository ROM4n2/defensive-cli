package run

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/engine"
	"github.com/ROM4n2/defensive-cli/v5/internal/gate"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/process"
	"github.com/ROM4n2/defensive-cli/v5/internal/reuse"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

type targetedPythonProofPlan struct {
	eligible      bool
	gitDir        string
	baseline      storage.ImpactBaselineRecord
	fingerprint   string
	targetLabel   string
	isFile        bool
	autoMode      bool
	reportPath    string
	fallbackUnits []string
}

func cleanupTargetedPythonProof(p *targetedPythonProofPlan) {
	if p == nil || p.reportPath == "" {
		return
	}
	_ = os.Remove(p.reportPath)
	p.reportPath = ""
}

func hasDisqualifiedPytestArg(argv []string, rawTarget string) bool {
	if strings.Contains(rawTarget, "::") {
		return true
	}
	for _, arg := range argv {
		if arg == "--junitxml" || strings.HasPrefix(arg, "--junitxml=") || strings.Contains(arg, "::") {
			return true
		}
	}
	return false
}

// prepareTargetedPythonProof performs fail-fast eligibility checks before an
// explicit pytest target run. When eligible, it attaches an ephemeral
// --junitxml report inside gitDir so passing units can write through UnitProof
// entries without issuing a Stop receipt. Any disqualifier returns eligible=false.
func prepareTargetedPythonProof(ctx context.Context, root, base, gitDir, initialTree string, cfg config.Config, engineName string, acceptance bool, plan testplan.Plan, options Options, deadline time.Time, invocations []invocation) (targetedPythonProofPlan, []invocation) {
	if options.Target == nil || acceptance || options.Fresh || options.Filter != "" || plan.RecordReceipt {
		return targetedPythonProofPlan{}, invocations
	}
	if engineName != "pytest" || len(cfg.FastCommand) > 0 || reuse.DisabledByCI(os.Environ()) || len(invocations) != 1 {
		return targetedPythonProofPlan{}, invocations
	}
	if pyOK, mismatch := resolvePythonImpactAdapter(root, cfg); !pyOK || mismatch != "" {
		return targetedPythonProofPlan{}, invocations
	}
	if eligible, _ := engine.PythonCommandAllowlisted(cfg.TestCommand); !eligible {
		return targetedPythonProofPlan{}, invocations
	}
	if hasDisqualifiedPytestArg(plan.Argv, *options.Target) {
		return targetedPythonProofPlan{}, invocations
	}
	bareOpts := options
	bareOpts.Target = nil
	dec := testplan.EvaluateAutoAdmission(buildAdmissionInput(root, cfg, engineName, false, bareOpts))
	autoMode := dec.AutoMode && !dec.Reviewed
	if dec.Verdict == testplan.AdmissionBlockMixedOrNested || (!cfg.Impact.IsReviewed() && !autoMode) {
		return targetedPythonProofPlan{}, invocations
	}
	targetLabel, err := testplan.ValidateTarget(root, *options.Target, base)
	if err != nil {
		return targetedPythonProofPlan{}, invocations
	}
	fullTarget := filepath.Join(root, filepath.FromSlash(targetLabel))
	info, statErr := os.Stat(fullTarget)
	if statErr != nil || (!info.IsDir() && !strings.HasSuffix(targetLabel, ".py")) {
		return targetedPythonProofPlan{}, invocations
	}
	if storage.ScopeBaselineInvalidated(gitDir) {
		return targetedPythonProofPlan{}, invocations
	}
	baseline, baseOK := storage.LoadImpactBaseline(storage.ImpactBaselinePath(gitDir))
	if !baseOK || baseline.Adapter != "pytest" || baseline.Tree == "" || baseline.Fingerprint == "" {
		return targetedPythonProofPlan{}, invocations
	}
	cachePath := storage.UnitCachePath(gitDir)
	if isExistingRegularFile(cachePath) {
		if _, cacheOK := storage.LoadUnitCache(cachePath); !cacheOK {
			return targetedPythonProofPlan{}, invocations
		}
	}
	probeStart := time.Now()
	fp, _, fpOK := pythonImpactFingerprint(ctx, root, initialTree, cfg, cfg.TestCommand, deadline)
	options.stats.addProbe(probeStart)
	if !fpOK || fp != baseline.Fingerprint {
		return targetedPythonProofPlan{}, invocations
	}
	tmpFile, err := os.CreateTemp(gitDir, pythonReportTempPattern)
	if err != nil {
		return targetedPythonProofPlan{}, invocations
	}
	reportPath := tmpFile.Name()
	_ = tmpFile.Close()
	argv := append(append([]string(nil), invocations[0].Argv...), "--junitxml="+reportPath)
	if argvByteLen(argv) > maxNodeArgvBytes {
		_ = os.Remove(reportPath)
		return targetedPythonProofPlan{}, invocations
	}
	var fallbackUnits []string
	if !info.IsDir() {
		fallbackUnits = []string{targetLabel}
	}
	return targetedPythonProofPlan{
		eligible:      true,
		gitDir:        gitDir,
		baseline:      baseline,
		fingerprint:   fp,
		targetLabel:   targetLabel,
		isFile:        !info.IsDir(),
		autoMode:      autoMode,
		reportPath:    reportPath,
		fallbackUnits: fallbackUnits,
	}, []invocation{{Argv: argv, Label: invocations[0].Label}}
}

func pythonTargetMatches(unitID, targetLabel string, isFile bool) bool {
	if targetLabel == "." {
		return true
	}
	if isFile {
		return unitID == targetLabel
	}
	return strings.HasPrefix(unitID, targetLabel+"/")
}

func pythonChangesOwnedAndNoRootConftestDep(changes []testplan.TreeChange, oldSnap, newSnap testplan.PythonGraphSnapshot) bool {
	revDeps := make(map[string]map[string]bool)
	addGraph := func(snap testplan.PythonGraphSnapshot) {
		for file, node := range snap.Nodes {
			for _, depMod := range node.Imports {
				if revDeps[depMod] == nil {
					revDeps[depMod] = make(map[string]bool)
				}
				revDeps[depMod][file] = true
			}
		}
	}
	addGraph(oldSnap)
	addGraph(newSnap)

	queue := make([]string, 0)
	for _, c := range changes {
		norm := strings.ReplaceAll(strings.TrimSpace(c.Path), `\`, `/`)
		if !strings.HasSuffix(norm, ".py") {
			continue
		}
		newNode, inNew := newSnap.Nodes[norm]
		oldNode, inOld := oldSnap.Nodes[norm]
		if !inNew && !inOld {
			return false
		}
		if inNew && newNode.Module != "" {
			queue = append(queue, newNode.Module)
		}
		if inOld && oldNode.Module != "" {
			queue = append(queue, oldNode.Module)
		}
	}

	visitedMods := make(map[string]bool)
	visitedFiles := make(map[string]bool)
	for i := 0; i < len(queue); i++ {
		mod := queue[i]
		if visitedMods[mod] {
			continue
		}
		visitedMods[mod] = true
		for impFile := range revDeps[mod] {
			if visitedFiles[impFile] {
				continue
			}
			visitedFiles[impFile] = true
			if testplan.IsRootLevelConftest(impFile) {
				return false
			}
			if node, ok := newSnap.Nodes[impFile]; ok && node.Module != "" && !visitedMods[node.Module] {
				queue = append(queue, node.Module)
			}
			if node, ok := oldSnap.Nodes[impFile]; ok && node.Module != "" && !visitedMods[node.Module] {
				queue = append(queue, node.Module)
			}
		}
	}
	return true
}

func pythonMatchedTriggerTargetsValid(changes []testplan.TreeChange, triggers []testplan.ImpactTriggerRule, testFiles []string) bool {
	if len(triggers) == 0 {
		return true
	}
	known := make(map[string]bool, len(testFiles))
	for _, tf := range testFiles {
		known[tf] = true
	}
	for _, trig := range triggers {
		if trig.All {
			continue
		}
		matched := false
		for _, pat := range trig.Paths {
			re, err := regexp.Compile("^" + gate.GlobToRegex(pat) + "$")
			if err != nil {
				return false
			}
			for _, c := range changes {
				norm := strings.ReplaceAll(strings.TrimSpace(c.Path), `\`, `/`)
				norm = strings.TrimPrefix(norm, "./")
				if re.MatchString(norm) {
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
		if !matched {
			continue
		}
		targets := trig.Targets
		if len(targets) == 0 {
			targets = trig.Packages
		}
		for _, raw := range targets {
			norm := strings.ReplaceAll(strings.TrimSpace(raw), `\`, `/`)
			norm = strings.TrimPrefix(norm, "./")
			if !known[norm] {
				return false
			}
		}
	}
	return true
}

// buildTargetedPythonProofs runs strictly after targeted pytest exits 0 with
// positive runEvidence and before finalTree verification; persistence still
// happens only inside receipt.VerdictTargetedPass after finalTree == initialTree.
func buildTargetedPythonProofs(root string, cfg config.Config, initialTree string, prep targetedPythonProofPlan, results []process.Result) map[string]reuse.UnitProof {
	if !prep.eligible || len(results) != 1 || results[0].ExitCode != 0 {
		return nil
	}
	rawReport, reportOK := readBoundedReport(prep.reportPath)
	if !reportOK {
		return nil
	}
	ev, parseOK := engine.ParsePytestJUnitXML(rawReport)
	if !parseOK || !ev.Success || ev.TotalPassed <= 0 {
		return nil
	}
	rawChanges, diffOK := git.DiffTreeStatus(root, prep.baseline.Tree, initialTree)
	if !diffOK || len(rawChanges) == 0 {
		return nil
	}
	changes := make([]testplan.TreeChange, len(rawChanges))
	for i, c := range rawChanges {
		changes[i] = testplan.TreeChange{Status: c.Status, Path: c.Path}
	}
	triggers := triggerRulesFromConfig(cfg.Impact.Triggers)
	if testplan.PythonImpactDeltaDisqualifier(changes, cfg.Scopes.SharedPaths, triggers) != "" {
		return nil
	}
	blobs, blobsOK := git.TreeBlobHashes(root, initialTree)
	if !blobsOK {
		return nil
	}
	sources, _, readOK := readPythonSources(root, blobs)
	if !readOK {
		return nil
	}
	newSnap, _, snapOK := testplan.BuildPythonGraphSnapshot(sources)
	if !snapOK {
		return nil
	}
	oldSnap := baselineToPythonSnapshot(prep.baseline)
	if _, risky := testplan.CheckPythonGraphDynamicRisks(&oldSnap); risky {
		return nil
	}
	if _, risky := testplan.CheckPythonGraphDynamicRisks(&newSnap); risky {
		return nil
	}
	if !pythonChangesOwnedAndNoRootConftestDep(changes, oldSnap, newSnap) {
		return nil
	}
	if !pythonMatchedTriggerTargetsValid(changes, triggers, newSnap.TestFiles) {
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
	for _, id := range newSnap.TestFiles {
		if !pythonTargetMatches(id, prep.targetLabel, prep.isFile) {
			continue
		}
		f, exists := matchPythonFileEvidence(root, ev, id)
		if !exists || !f.OK || f.Failed > 0 || f.Passed <= 0 {
			continue
		}
		policy := testplan.EvaluatePythonUnitCachePolicy(testplan.PythonUnitCachePolicyInput{
			UnitID:          id,
			OldGraph:        &oldSnap,
			NewGraph:        &newSnap,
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
			Cacheable:      true,
			TreeBoundCache: policy.TreeBoundCache,
		}
		unitHash := pythonUnitHash(unit, cfg.TestCommand, initialTree, newSnap, blobs)
		if unitHash == "" {
			continue
		}
		proofs[id] = reuse.UnitProof{
			BaselineTree: prep.baseline.Tree,
			Fingerprint:  prep.fingerprint,
			UnitHash:     unitHash,
			PassedCount:  f.Passed,
			VerifiedAt:   verifiedAt,
		}
	}
	if len(proofs) == 0 {
		return nil
	}
	return proofs
}
