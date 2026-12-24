package storage

import (
	"encoding/json"
	"path/filepath"
)

const (
	UnitCacheFileName = "dfs-unit-cache.json"
	UnitCacheSchema   = 1
)

// FullPassRecord is the wire format for one bounded LRU full-suite cache entry.
type FullPassRecord struct {
	Tree        string `json:"tree"`
	Fingerprint string `json:"fingerprint"`
	VerifiedAt  string `json:"verified_at"`
	LastUsedAt  string `json:"last_used_at,omitempty"`
}

// UnitProofRecord is the wire format for one positive-evidence unit proof.
type UnitProofRecord struct {
	BaselineTree string `json:"baseline_tree"`
	Fingerprint  string `json:"fingerprint"`
	UnitHash     string `json:"unit_hash"`
	PassedCount  int    `json:"passed_count"`
	VerifiedAt   string `json:"verified_at"`
}

// UnitCacheRecord persists multi-tree full-suite LRU entries, unit proofs, and
// last_failed_units strictly under <git-dir>/ with a 2 MiB hard cap.
type UnitCacheRecord struct {
	Schema          int                        `json:"schema"`
	FullEntries     []FullPassRecord           `json:"full_entries,omitempty"`
	UnitProofs      map[string]UnitProofRecord `json:"unit_proofs,omitempty"`
	LastFailedUnits []string                   `json:"last_failed_units,omitempty"`
}

func UnitCachePath(gitDir string) string {
	return filepath.Join(gitDir, UnitCacheFileName)
}

func LoadUnitCache(path string) (UnitCacheRecord, bool) {
	body, ok := readBoundedRegularFile(path, MaxCacheFileBytes)
	if !ok {
		return UnitCacheRecord{}, false
	}
	var record UnitCacheRecord
	if err := json.Unmarshal(body, &record); err != nil {
		return UnitCacheRecord{}, false
	}
	if record.Schema != UnitCacheSchema {
		return UnitCacheRecord{}, false
	}
	return record, true
}

func SaveUnitCache(path string, record UnitCacheRecord) error {
	if record.Schema == 0 {
		record.Schema = UnitCacheSchema
	}
	return writeBoundedAtomic(path, record, MaxCacheFileBytes)
}

func DiscardUnitCache(path string) error {
	return discardFile(path)
}
