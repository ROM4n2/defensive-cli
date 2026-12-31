package reuse

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"sort"
	"time"
)

const (
	UnitCacheSchema       = 1
	DefaultMaxFullEntries = 8
	MaxFullEntriesLimit   = 32
)

// FullPassEntry records one verified full-suite tree hash inside a bounded LRU.
type FullPassEntry struct {
	Tree        string `json:"tree"`
	Fingerprint string `json:"fingerprint"`
	VerifiedAt  string `json:"verified_at"`
	LastUsedAt  string `json:"last_used_at,omitempty"`
}

// UnitProof records a positive, non-zero-test verification of one package unit
// anchored to a specific baseline tree and fingerprint.
type UnitProof struct {
	BaselineTree string `json:"baseline_tree"`
	Fingerprint  string `json:"fingerprint"`
	UnitHash     string `json:"unit_hash"`
	PassedCount  int    `json:"passed_count"`
	VerifiedAt   string `json:"verified_at"`
}

// UnitCacheState is the pure in-memory model for dfs-unit-cache.json.
type UnitCacheState struct {
	Schema          int                  `json:"schema"`
	FullEntries     []FullPassEntry      `json:"full_entries,omitempty"`
	UnitProofs      map[string]UnitProof `json:"unit_proofs,omitempty"`
	LastFailedUnits []string             `json:"last_failed_units,omitempty"`
}

func validCacheTimestamp(value string) bool {
	if len(value) == 0 || len(value) >= 64 {
		return false
	}
	_, err := time.Parse(time.RFC3339Nano, value)
	return err == nil
}

// ComputeUnitHash binds unit ID, effective argv, and sorted file blob hashes.
func ComputeUnitHash(unitID string, argv []string, files map[string]string) string {
	return computeUnitHash(unitID, argv, files, "")
}

// ComputeTreeBoundUnitHash conservatively covers declared non-import inputs by
// binding the proof to the whole current Git tree. Its distinct key also makes
// older import-only proofs ineligible for explicitly cacheable trigger targets.
func ComputeTreeBoundUnitHash(unitID string, argv []string, tree string) string {
	if tree == "" {
		return ""
	}
	return computeUnitHash(unitID, argv, nil, tree)
}

func computeUnitHash(unitID string, argv []string, files map[string]string, tree string) string {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	pairs := make([][2]string, len(paths))
	for i, p := range paths {
		pairs[i] = [2]string{p, files[p]}
	}
	payload := struct {
		UnitID string      `json:"unit_id"`
		Argv   []string    `json:"argv"`
		Files  [][2]string `json:"files"`
		Tree   string      `json:"tree,omitempty"`
	}{
		UnitID: unitID,
		Argv:   argv,
		Files:  pairs,
		Tree:   tree,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// LookupFullPass returns the recorded verification timestamp when (tree, fingerprint)
// hits the bounded full-suite cache.
func LookupFullPass(state UnitCacheState, tree, fingerprint string) (string, bool) {
	if state.Schema != UnitCacheSchema || tree == "" || fingerprint == "" {
		return "", false
	}
	for _, entry := range state.FullEntries {
		if entry.Tree == tree && entry.Fingerprint == fingerprint && validCacheTimestamp(entry.VerifiedAt) {
			return entry.VerifiedAt, true
		}
	}
	return "", false
}

// UpsertFullPass inserts or refreshes (tree, fingerprint) at the MRU tail and evicts
// oldest entries past maxEntries.
func UpsertFullPass(state *UnitCacheState, tree, fingerprint, verifiedAt string, maxEntries int) {
	if tree == "" || fingerprint == "" || !validCacheTimestamp(verifiedAt) {
		return
	}
	if maxEntries <= 0 {
		maxEntries = DefaultMaxFullEntries
	}
	if maxEntries > MaxFullEntriesLimit {
		maxEntries = MaxFullEntriesLimit
	}
	state.Schema = UnitCacheSchema
	filtered := make([]FullPassEntry, 0, len(state.FullEntries)+1)
	for _, entry := range state.FullEntries {
		if entry.Tree == tree && entry.Fingerprint == fingerprint {
			continue
		}
		filtered = append(filtered, entry)
	}
	filtered = append(filtered, FullPassEntry{
		Tree:        tree,
		Fingerprint: fingerprint,
		VerifiedAt:  verifiedAt,
		LastUsedAt:  verifiedAt,
	})
	if len(filtered) > maxEntries {
		filtered = filtered[len(filtered)-maxEntries:]
	}
	state.FullEntries = filtered
}

// LookupUnitPass validates whether a cached unit proof can satisfy unitID cleanly.
// Zero-test proofs (#104), non-cacheable units, and last_failed_units always miss.
func LookupUnitPass(state UnitCacheState, unitID, baselineTree, fingerprint, unitHash string, cacheable bool) (UnitProof, bool) {
	if state.Schema != UnitCacheSchema || !cacheable {
		return UnitProof{}, false
	}
	if baselineTree == "" || fingerprint == "" || unitHash == "" {
		return UnitProof{}, false
	}
	if slices.Contains(state.LastFailedUnits, unitID) {
		return UnitProof{}, false
	}
	proof, ok := state.UnitProofs[unitID]
	if !ok || proof.PassedCount <= 0 {
		return UnitProof{}, false
	}
	if proof.BaselineTree != baselineTree || proof.Fingerprint != fingerprint || proof.UnitHash != unitHash {
		return UnitProof{}, false
	}
	if !validCacheTimestamp(proof.VerifiedAt) {
		return UnitProof{}, false
	}
	return proof, true
}

// RecordUnitPasses writes only positive-evidence proofs (#104) and clears those
// units from LastFailedUnits.
func RecordUnitPasses(state *UnitCacheState, passes map[string]UnitProof) {
	state.Schema = UnitCacheSchema
	if state.UnitProofs == nil {
		state.UnitProofs = make(map[string]UnitProof)
	}
	cleared := make(map[string]bool)
	for id, proof := range passes {
		if id == "" || proof.PassedCount <= 0 || proof.BaselineTree == "" || proof.Fingerprint == "" || proof.UnitHash == "" || !validCacheTimestamp(proof.VerifiedAt) {
			continue
		}
		state.UnitProofs[id] = proof
		cleared[id] = true
	}
	if len(cleared) > 0 && len(state.LastFailedUnits) > 0 {
		remaining := make([]string, 0, len(state.LastFailedUnits))
		for _, id := range state.LastFailedUnits {
			if !cleared[id] {
				remaining = append(remaining, id)
			}
		}
		state.LastFailedUnits = remaining
	}
}

// RecordTargetedUnitPasses records positive-evidence proofs from an explicit
// targeted run without clearing LastFailedUnits or altering FullEntries.
// Units currently listed in LastFailedUnits are skipped so a targeted run
// cannot retire a failure marker before a full verification succeeds.
func RecordTargetedUnitPasses(state *UnitCacheState, passes map[string]UnitProof) int {
	if len(passes) == 0 {
		return 0
	}
	state.Schema = UnitCacheSchema
	if state.UnitProofs == nil {
		state.UnitProofs = make(map[string]UnitProof)
	}
	saved := 0
	for id, proof := range passes {
		if id == "" || proof.PassedCount <= 0 || proof.BaselineTree == "" || proof.Fingerprint == "" || proof.UnitHash == "" || !validCacheTimestamp(proof.VerifiedAt) {
			continue
		}
		if slices.Contains(state.LastFailedUnits, id) {
			continue
		}
		state.UnitProofs[id] = proof
		saved++
	}
	return saved
}

// InvalidateCacheForFailure evicts matching full-tree entries (#103), drops unit
// proofs for failedUnits, and records failedUnits for unconditional next rerun.
func InvalidateCacheForFailure(state *UnitCacheState, tree string, failedUnits []string) {
	state.Schema = UnitCacheSchema
	if tree != "" && len(state.FullEntries) > 0 {
		kept := make([]FullPassEntry, 0, len(state.FullEntries))
		for _, entry := range state.FullEntries {
			if entry.Tree != tree {
				kept = append(kept, entry)
			}
		}
		state.FullEntries = kept
	}
	failedSet := make(map[string]bool, len(state.LastFailedUnits)+len(failedUnits))
	for _, id := range state.LastFailedUnits {
		if id != "" {
			failedSet[id] = true
		}
	}
	for _, id := range failedUnits {
		if id == "" {
			continue
		}
		delete(state.UnitProofs, id)
		failedSet[id] = true
	}
	if len(failedSet) == 0 {
		state.LastFailedUnits = nil
		return
	}
	merged := make([]string, 0, len(failedSet))
	for id := range failedSet {
		merged = append(merged, id)
	}
	sort.Strings(merged)
	state.LastFailedUnits = merged
}
