package run

import (
	"context"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/engine"
	"github.com/ROM4n2/defensive-cli/v5/internal/reuse"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func maxFullEntriesForConfig(cfg config.Config) int {
	if cfg.Cache.MaxFullEntries > 0 {
		return cfg.Cache.MaxFullEntries
	}
	return reuse.DefaultMaxFullEntries
}

func storageToReuseUnitCache(rec storage.UnitCacheRecord) reuse.UnitCacheState {
	state := reuse.UnitCacheState{
		Schema:          rec.Schema,
		LastFailedUnits: append([]string(nil), rec.LastFailedUnits...),
	}
	if len(rec.FullEntries) > 0 {
		state.FullEntries = make([]reuse.FullPassEntry, len(rec.FullEntries))
		for i, e := range rec.FullEntries {
			state.FullEntries[i] = reuse.FullPassEntry{
				Tree: e.Tree, Fingerprint: e.Fingerprint, VerifiedAt: e.VerifiedAt, LastUsedAt: e.LastUsedAt,
			}
		}
	}
	if len(rec.UnitProofs) > 0 {
		state.UnitProofs = make(map[string]reuse.UnitProof, len(rec.UnitProofs))
		for id, p := range rec.UnitProofs {
			state.UnitProofs[id] = reuse.UnitProof{
				BaselineTree: p.BaselineTree, Fingerprint: p.Fingerprint, UnitHash: p.UnitHash,
				PassedCount: p.PassedCount, VerifiedAt: p.VerifiedAt,
			}
		}
	}
	return state
}

func reuseToStorageUnitCache(state reuse.UnitCacheState) storage.UnitCacheRecord {
	rec := storage.UnitCacheRecord{
		Schema:          reuse.UnitCacheSchema,
		LastFailedUnits: append([]string(nil), state.LastFailedUnits...),
	}
	if len(state.FullEntries) > 0 {
		rec.FullEntries = make([]storage.FullPassRecord, len(state.FullEntries))
		for i, e := range state.FullEntries {
			rec.FullEntries[i] = storage.FullPassRecord{
				Tree: e.Tree, Fingerprint: e.Fingerprint, VerifiedAt: e.VerifiedAt, LastUsedAt: e.LastUsedAt,
			}
		}
	}
	if len(state.UnitProofs) > 0 {
		rec.UnitProofs = make(map[string]storage.UnitProofRecord, len(state.UnitProofs))
		for id, p := range state.UnitProofs {
			rec.UnitProofs[id] = storage.UnitProofRecord{
				BaselineTree: p.BaselineTree, Fingerprint: p.Fingerprint, UnitHash: p.UnitHash,
				PassedCount: p.PassedCount, VerifiedAt: p.VerifiedAt,
			}
		}
	}
	return rec
}

func loadUnitCacheState(gitDir string) reuse.UnitCacheState {
	return loadUnitCacheStateWithTelemetry(gitDir, "")
}

func loadUnitCacheStateSilent(gitDir string) reuse.UnitCacheState {
	if rec, ok := storage.LoadUnitCache(storage.UnitCachePath(gitDir)); ok {
		return storageToReuseUnitCache(rec)
	}
	return reuse.UnitCacheState{Schema: reuse.UnitCacheSchema}
}

func loadUnitCacheStateWithTelemetry(gitDir, version string) reuse.UnitCacheState {
	path := storage.UnitCachePath(gitDir)
	if rec, ok := storage.LoadUnitCache(path); ok {
		return storageToReuseUnitCache(rec)
	}
	if isExistingRegularFile(path) {
		recordRunEvent(gitDir, storage.CLIEventCorruptStateDiscarded, version, storage.UnitCacheFileName+" unreadable or schema mismatch")
	}
	return reuse.UnitCacheState{Schema: reuse.UnitCacheSchema}
}

// persistFailureCache runs synchronously (independent of any cancelled ctx) and
// returns write errors so callers never swallow #103 invalidation failures.
func persistFailureCache(gitDir, tree string, failedUnits []string) error {
	path := storage.UnitCachePath(gitDir)
	state := loadUnitCacheStateSilent(gitDir)
	reuse.InvalidateCacheForFailure(&state, tree, failedUnits)
	return storage.SaveUnitCache(path, reuseToStorageUnitCache(state))
}

func appendCacheInvalidationErr(res Result, err error) Result {
	if err != nil {
		msg := strings.Join(strings.Fields(err.Error()), " ")
		res.Reason += " Cache invalidation incomplete: " + msg + "."
	}
	return res
}

func clearPassedFromLastFailed(state *reuse.UnitCacheState, passed map[string]bool) {
	if len(passed) == 0 || len(state.LastFailedUnits) == 0 {
		return
	}
	kept := make([]string, 0, len(state.LastFailedUnits))
	for _, id := range state.LastFailedUnits {
		if !passed[id] {
			kept = append(kept, id)
		}
	}
	state.LastFailedUnits = kept
}

func baselineToSnapshot(rec storage.ImpactBaselineRecord) testplan.GoGraphSnapshot {
	nodes := make(map[string]testplan.GoGraphNode, len(rec.Nodes))
	for id, n := range rec.Nodes {
		nodes[id] = testplan.GoGraphNode{
			ImportPath:     n.ImportPath,
			Dir:            n.Dir,
			ModuleDir:      n.ModuleDir,
			HasTests:       n.HasTests,
			Imports:        append([]string(nil), n.Imports...),
			TestImports:    append([]string(nil), n.TestImports...),
			XTestImports:   append([]string(nil), n.XTestImports...),
			Deps:           append([]string(nil), n.Deps...),
			CodeFiles:      append([]string(nil), n.CodeFiles...),
			TestFiles:      append([]string(nil), n.TestFiles...),
			CgoFiles:       append([]string(nil), n.CgoFiles...),
			IgnoredGoFiles: append([]string(nil), n.IgnoredGoFiles...),
			InvalidGoFiles: append([]string(nil), n.InvalidGoFiles...),
			DirectTestExec: n.DirectTestExec,
		}
	}
	return testplan.GoGraphSnapshot{Nodes: nodes}
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func reuseToStorageFingerprintParts(p reuse.FingerprintParts) *storage.BaselineFingerprintParts {
	if !p.Complete() {
		return nil
	}
	return &storage.BaselineFingerprintParts{
		Policy:            p.Policy,
		PolicyHash:        p.PolicyHash,
		CommandHash:       p.CommandHash,
		ToolsHash:         p.ToolsHash,
		EnvHash:           p.EnvHash,
		EnvCategoryHashes: cloneStringMap(p.EnvCategoryHashes),
		EnvKeyDigests:     cloneStringMap(p.EnvKeyDigests),
	}
}

func storageToReuseFingerprintParts(p *storage.BaselineFingerprintParts) reuse.FingerprintParts {
	if p == nil {
		return reuse.FingerprintParts{}
	}
	return reuse.FingerprintParts{
		Policy:            p.Policy,
		PolicyHash:        p.PolicyHash,
		CommandHash:       p.CommandHash,
		ToolsHash:         p.ToolsHash,
		EnvHash:           p.EnvHash,
		EnvCategoryHashes: cloneStringMap(p.EnvCategoryHashes),
		EnvKeyDigests:     cloneStringMap(p.EnvKeyDigests),
	}
}

func snapshotToBaseline(tree, fingerprint string, fpParts reuse.FingerprintParts, verifiedAt string, snap testplan.GoGraphSnapshot) storage.ImpactBaselineRecord {
	nodes := make(map[string]storage.BaselineGraphNode, len(snap.Nodes))
	for id, n := range snap.Nodes {
		nodes[id] = storage.BaselineGraphNode{
			ImportPath:     n.ImportPath,
			Dir:            n.Dir,
			ModuleDir:      n.ModuleDir,
			HasTests:       n.HasTests,
			Imports:        append([]string(nil), n.Imports...),
			TestImports:    append([]string(nil), n.TestImports...),
			XTestImports:   append([]string(nil), n.XTestImports...),
			Deps:           append([]string(nil), n.Deps...),
			CodeFiles:      append([]string(nil), n.CodeFiles...),
			TestFiles:      append([]string(nil), n.TestFiles...),
			CgoFiles:       append([]string(nil), n.CgoFiles...),
			IgnoredGoFiles: append([]string(nil), n.IgnoredGoFiles...),
			InvalidGoFiles: append([]string(nil), n.InvalidGoFiles...),
			DirectTestExec: n.DirectTestExec,
		}
	}
	return storage.ImpactBaselineRecord{
		Schema:           storage.ImpactBaselineSchema,
		Tree:             tree,
		Fingerprint:      fingerprint,
		FingerprintParts: reuseToStorageFingerprintParts(fpParts),
		VerifiedAt:       verifiedAt,
		Nodes:            nodes,
	}
}

func triggerRulesFromConfig(rules []config.ImpactTrigger) []testplan.ImpactTriggerRule {
	out := make([]testplan.ImpactTriggerRule, 0, len(rules))
	for _, r := range rules {
		out = append(out, testplan.ImpactTriggerRule{
			Name:      r.Name,
			Paths:     append([]string(nil), r.Paths...),
			Packages:  append([]string(nil), r.Packages...),
			Targets:   append([]string(nil), r.Targets...),
			All:       r.All,
			Cacheable: r.Cacheable,
		})
	}
	return out
}

func impactFingerprint(root string, cfg config.Config, invocations []invocation, deadline time.Time) (string, reuse.FingerprintParts, bool) {
	candidates := make([]reuse.Candidate, 0, len(invocations))
	for _, inv := range invocations {
		// Full fallback receives these exact normalized invocations. Never
		// fingerprint a hypothetical command that will not be executed.
		candidates = append(candidates, reuse.Candidate{Argv: inv.Argv, Label: inv.Label})
	}
	probeEnd := time.Now().Add(3 * time.Second)
	if !deadline.IsZero() && deadline.Before(probeEnd) {
		probeEnd = deadline
	}
	tools, ok := probeGoInputs(root, invocations, probeEnd)
	if !ok {
		return "", reuse.FingerprintParts{}, false
	}
	fp, parts := reuse.GoFingerprintWithOptions(candidates, tools, os.Environ(), envPolicyOptions(cfg))
	return fp, parts, fp != ""
}

func impactUnitHash(unit testplan.SelectedUnit, tree string, snap testplan.GoGraphSnapshot, blobs map[string]string) string {
	if unit.TreeBoundCache {
		return reuse.ComputeTreeBoundUnitHash(unit.ID, unit.Argv, tree)
	}
	return reuse.ComputeUnitHash(unit.ID, unit.Argv, collectUnitBlobs(unit.ID, snap, blobs))
}

func collectUnitBlobs(unitID string, snap testplan.GoGraphSnapshot, blobs map[string]string) map[string]string {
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
		edgeLists := [][]string{node.Imports, node.Deps}
		if id == unitID {
			// Only the tested unit itself compiles its own test files and test imports.
			// Transitive dependencies contribute production code and embed files only,
			// ensuring parity between single-package and full-repo `go list -deps -test`.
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
	files := make(map[string]string)
	for id := range visited {
		node := snap.Nodes[id]
		fileLists := [][]string{node.CodeFiles, node.CgoFiles}
		if id == unitID {
			fileLists = append(fileLists, node.TestFiles)
		}
		for _, list := range fileLists {
			for _, f := range list {
				if h, ok := blobs[f]; ok {
					files[f] = h
				}
			}
		}
		if id != unitID {
			continue
		}
		prefix := "testdata/"
		if node.Dir != "." && node.Dir != "" {
			prefix = node.Dir + "/testdata/"
		}
		for path, h := range blobs {
			if strings.HasPrefix(path, prefix) {
				files[path] = h
			}
		}
	}
	return files
}

func failedPackagesFromStream(stdout string, fallback []string) []string {
	pkgEv, ok := engine.NativeGoPackageEvidence(stdout)
	if !ok {
		return fallback
	}
	failed := make([]string, 0)
	for id, ev := range pkgEv {
		if ev.Failed {
			failed = append(failed, id)
		}
	}
	if len(failed) == 0 {
		return fallback
	}
	sort.Strings(failed)
	return failed
}

func saveImpactBaselineAfterFull(ctx context.Context, root, gitDir, tree, fingerprint string, fpParts reuse.FingerprintParts, verifiedAt string, maxEntries int, saveBaseline bool, moduleLabels ...string) {
	if saveBaseline && ctx.Err() == nil {
		if pkgs, reason, _ := probeImpactPackagesForModulesCtx(ctx, root, moduleLabels); reason == "" {
			if snap, _, ok := testplan.BuildGoGraphSnapshot(root, pkgs); ok {
				_ = storage.SaveImpactBaseline(
					storage.ImpactBaselinePath(gitDir),
					snapshotToBaseline(tree, fingerprint, fpParts, verifiedAt, snap),
				)
			}
		}
	}
	state := loadUnitCacheStateSilent(gitDir)
	reuse.UpsertFullPass(&state, tree, fingerprint, verifiedAt, maxEntries)
	// A passing full suite satisfies all prior failures, including deleted/renamed packages.
	state.LastFailedUnits = nil
	_ = storage.SaveUnitCache(storage.UnitCachePath(gitDir), reuseToStorageUnitCache(state))
}
