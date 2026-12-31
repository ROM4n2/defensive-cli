package reuse

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
)

const (
	envKeyDigestPrefix   = "dfs-env-key-v1\x00"
	envEntryDigestPrefix = "dfs-env-entry-v1\x00"
	envDigestHexLen      = 16
)

func shortSHA256Hex(prefix, value string) string {
	sum := sha256.Sum256([]byte(prefix + value))
	return hex.EncodeToString(sum[:])[:envDigestHexLen]
}

// ComputeEnvKeyDigests returns per-key digests suitable for persistence without
// exposing raw env key names or values, alongside a live-only reverse map from
// key digest to raw key name (never persisted or logged).
func ComputeEnvKeyDigests(normEnv []string) (digests map[string]string, names map[string]string) {
	if len(normEnv) == 0 {
		return nil, nil
	}
	digests = make(map[string]string, len(normEnv))
	names = make(map[string]string, len(normEnv))
	for _, entry := range normEnv {
		k := envEntryKey(entry)
		if k == "" {
			continue
		}
		dk := shortSHA256Hex(envKeyDigestPrefix, k)
		dv := shortSHA256Hex(envEntryDigestPrefix, entry)
		digests[dk] = dv
		names[dk] = k
	}
	if len(digests) == 0 {
		return nil, nil
	}
	return digests, names
}

// ChangedEnvKeyNames reports sorted names of env keys added or changed relative
// to old, resolved strictly from cur.EnvKeyNames (live process env). Removed
// keys are only counted because raw names are never persisted.
func ChangedEnvKeyNames(old, cur FingerprintParts) (changed []string, removed int, ok bool) {
	if len(old.EnvKeyDigests) == 0 || len(cur.EnvKeyDigests) == 0 {
		return nil, 0, false
	}
	for dk, curVal := range cur.EnvKeyDigests {
		oldVal, existed := old.EnvKeyDigests[dk]
		if !existed || oldVal != curVal {
			if name := cur.EnvKeyNames[dk]; name != "" {
				changed = append(changed, name)
			}
		}
	}
	for dk := range old.EnvKeyDigests {
		if _, exists := cur.EnvKeyDigests[dk]; !exists {
			removed++
		}
	}
	sort.Strings(changed)
	return changed, removed, true
}
