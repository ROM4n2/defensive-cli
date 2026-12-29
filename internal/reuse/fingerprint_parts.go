package reuse

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"runtime"
	"sort"
	"strings"
)

const (
	EnvPolicyFull      = "full"
	EnvPolicyAllowlist = "allowlist"

	maxDiagnosticBytes = 200

	legacyFallbackNotice       = "impact baseline fingerprint changed"
	legacyFullEnvNotice        = "impact baseline fingerprint changed (full-env policy; review and set [tests.cache].env_keys to stabilize across sessions)"
	commandChangedNotice       = "test command changed"
	toolsChangedNotice         = "toolchain inputs changed"
	policyChangedNotice        = "env_keys policy changed"
	envChangedFullPolicyMsg    = "env changed under full-env policy; review and set [tests.cache].env_keys to stabilize across sessions"
	envChangedFullPolicyShort  = "env changed under full-env policy"
	envChangedAllowlistMsg     = "env changed under [tests.cache].env_keys allowlist"
	envChangedAllowlistShort   = "env changed under env_keys allowlist"
)

// FingerprintParts holds leak-free diagnostic component hashes. It is never
// used to authorize cache reuse; callers still match the full Fingerprint.
type FingerprintParts struct {
	Policy            string
	PolicyHash        string
	CommandHash       string
	ToolsHash         string
	EnvHash           string
	EnvCategoryHashes map[string]string
}

func (p FingerprintParts) Complete() bool {
	return p.Policy != "" && p.PolicyHash != "" &&
		p.CommandHash != "" && p.ToolsHash != "" && p.EnvHash != ""
}

func hashJSON(v any) string {
	encoded, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func policySpec(domain string, allowlist []string, allowlistSet bool) (string, []any) {
	if allowlistSet {
		keys := append([]string(nil), allowlist...)
		sort.Strings(keys)
		return EnvPolicyAllowlist, []any{domain, EnvPolicyAllowlist, keys}
	}
	return EnvPolicyFull, []any{domain, EnvPolicyFull}
}

func sortedConfigPairs(blobs map[string]string) [][2]string {
	pairs := make([][2]string, 0, len(blobs))
	for k, v := range blobs {
		pairs = append(pairs, [2]string{k, v})
	}
	sort.Slice(pairs, func(i, j int) bool {
		return pairs[i][0] < pairs[j][0]
	})
	return pairs
}

// GoFingerprintWithParts computes the exact same full Go fingerprint as
// FingerprintWithAllowlist alongside leak-free diagnostic component hashes.
func GoFingerprintWithParts(candidates []Candidate, tools any, env, allowlist []string, allowlistSet bool) (string, FingerprintParts) {
	normEnv := NormalizeEnvWithMode(env, allowlist, allowlistSet)
	policyMode, policy := policySpec(GoEnvPolicyDomain, allowlist, allowlistSet)
	fp := Fingerprint(candidates, []any{policy, tools}, normEnv)
	if fp == "" {
		return "", FingerprintParts{}
	}
	pairs := make([]any, len(candidates))
	for i, c := range candidates {
		pairs[i] = []any{c.Argv, c.Label}
	}
	return fp, FingerprintParts{
		Policy:            policyMode,
		PolicyHash:        hashJSON(policy),
		CommandHash:       hashJSON(pairs),
		ToolsHash:         hashJSON([]any{runtime.GOOS, runtime.GOARCH, tools}),
		EnvHash:           hashJSON(normEnv),
		EnvCategoryHashes: ComputeEnvCategoryHashes(normEnv),
	}
}

// NodeFingerprintWithParts computes the exact same full Node fingerprint as
// NodeFingerprintWithAllowlist alongside leak-free diagnostic component hashes.
func NodeFingerprintWithParts(command []string, tools NodeToolInputs, env, allowlist []string, allowlistSet bool) (string, FingerprintParts) {
	fp := NodeFingerprintWithAllowlist(command, tools, env, allowlist, allowlistSet)
	if fp == "" {
		return "", FingerprintParts{}
	}
	normEnv := NormalizeEnvWithMode(env, allowlist, allowlistSet)
	policyMode, policy := policySpec(NodeEnvPolicyDomain, allowlist, allowlistSet)
	return fp, FingerprintParts{
		Policy:      policyMode,
		PolicyHash:  hashJSON(policy),
		CommandHash: hashJSON(command),
		ToolsHash: hashJSON([]any{
			runtime.GOOS,
			runtime.GOARCH,
			tools.Adapter,
			tools.NodeVersion,
			tools.RunnerVersion,
			tools.PackageJSON,
			tools.LockfileName,
			tools.LockfileHash,
			sortedConfigPairs(tools.ConfigBlobs),
		}),
		EnvHash:           hashJSON(normEnv),
		EnvCategoryHashes: ComputeEnvCategoryHashes(normEnv),
	}
}

// PythonFingerprintWithParts computes the exact same full Python fingerprint as
// PythonFingerprintWithAllowlist alongside leak-free diagnostic component hashes.
func PythonFingerprintWithParts(command []string, tools PythonToolInputs, env, allowlist []string, allowlistSet bool) (string, FingerprintParts) {
	fp := PythonFingerprintWithAllowlist(command, tools, env, allowlist, allowlistSet)
	if fp == "" {
		return "", FingerprintParts{}
	}
	normEnv := NormalizeEnvWithMode(env, allowlist, allowlistSet)
	policyMode, policy := policySpec(PythonEnvPolicyDomain, allowlist, allowlistSet)
	return fp, FingerprintParts{
		Policy:      policyMode,
		PolicyHash:  hashJSON(policy),
		CommandHash: hashJSON(command),
		ToolsHash: hashJSON([]any{
			runtime.GOOS,
			runtime.GOARCH,
			tools.PythonVersion,
			tools.PytestVersion,
			tools.LockfileName,
			tools.LockfileHash,
			sortedConfigPairs(tools.ConfigBlobs),
		}),
		EnvHash:           hashJSON(normEnv),
		EnvCategoryHashes: ComputeEnvCategoryHashes(normEnv),
	}
}

// DescribeFingerprintChange returns a concise, leak-free fallback reason when
// baseline.Fingerprint != curFingerprint. Phrases intentionally omit "/" so
// telemetry sanitization never rewrites them as paths.
func DescribeFingerprintChange(old, cur FingerprintParts, envKeysSet bool) string {
	if !old.Complete() || !cur.Complete() {
		if !envKeysSet {
			return legacyFullEnvNotice
		}
		return legacyFallbackNotice
	}
	prefix := make([]string, 0, 3)
	if old.CommandHash != cur.CommandHash {
		prefix = append(prefix, commandChangedNotice)
	}
	if old.ToolsHash != cur.ToolsHash {
		prefix = append(prefix, toolsChangedNotice)
	}
	if old.Policy != cur.Policy || old.PolicyHash != cur.PolicyHash {
		prefix = append(prefix, policyChangedNotice)
	}
	envChanged := old.EnvHash != cur.EnvHash
	if !envChanged {
		if len(prefix) == 0 {
			return legacyFallbackNotice
		}
		return strings.Join(prefix, "; ")
	}
	envMsg := envChangedFullPolicyMsg
	envShort := envChangedFullPolicyShort
	if envKeysSet {
		envMsg = envChangedAllowlistMsg
		envShort = envChangedAllowlistShort
	}
	if changedCats := changedEnvCategories(old.EnvCategoryHashes, cur.EnvCategoryHashes); len(changedCats) > 0 {
		catSuffix := " (categories: " + strings.Join(changedCats, ", ") + ")"
		full := strings.Join(append(append([]string(nil), prefix...), envMsg+catSuffix), "; ")
		if len(full) <= maxDiagnosticBytes {
			return full
		}
		return strings.Join(append(append([]string(nil), prefix...), envShort+catSuffix), "; ")
	}
	return strings.Join(append(append([]string(nil), prefix...), envMsg), "; ")
}
