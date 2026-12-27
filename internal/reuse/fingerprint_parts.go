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

	legacyFallbackNotice      = "impact baseline fingerprint changed"
	legacyFullEnvNotice       = "impact baseline fingerprint changed (full-env policy; review and set [tests.cache].env_keys to stabilize across sessions)"
	commandChangedNotice      = "test command changed"
	toolsChangedNotice        = "toolchain inputs changed"
	policyChangedNotice       = "env_keys policy changed"
	envChangedFullPolicyMsg   = "env changed under full-env policy; review and set [tests.cache].env_keys to stabilize across sessions"
	envChangedAllowlistMsg    = "env changed under [tests.cache].env_keys allowlist"
)

// FingerprintParts holds leak-free diagnostic component hashes. It is never
// used to authorize cache reuse; callers still match the full Fingerprint.
type FingerprintParts struct {
	Policy      string
	PolicyHash  string
	CommandHash string
	ToolsHash   string
	EnvHash     string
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
	policyMode, policy := policySpec("dfs-cli-go-env-policy-v2", allowlist, allowlistSet)
	fp := Fingerprint(candidates, []any{policy, tools}, normEnv)
	if fp == "" {
		return "", FingerprintParts{}
	}
	pairs := make([]any, len(candidates))
	for i, c := range candidates {
		pairs[i] = []any{c.Argv, c.Label}
	}
	return fp, FingerprintParts{
		Policy:      policyMode,
		PolicyHash:  hashJSON(policy),
		CommandHash: hashJSON(pairs),
		ToolsHash:   hashJSON([]any{runtime.GOOS, runtime.GOARCH, tools}),
		EnvHash:     hashJSON(normEnv),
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
	policyMode, policy := policySpec("dfs-cli-node-env-policy-v2", allowlist, allowlistSet)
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
		EnvHash: hashJSON(normEnv),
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
	policyMode, policy := policySpec("dfs-cli-python-env-policy-v2", allowlist, allowlistSet)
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
		EnvHash: hashJSON(normEnv),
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
	changes := make([]string, 0, 4)
	if old.CommandHash != cur.CommandHash {
		changes = append(changes, commandChangedNotice)
	}
	if old.ToolsHash != cur.ToolsHash {
		changes = append(changes, toolsChangedNotice)
	}
	if old.Policy != cur.Policy || old.PolicyHash != cur.PolicyHash {
		changes = append(changes, policyChangedNotice)
	}
	if old.EnvHash != cur.EnvHash {
		if !envKeysSet {
			changes = append(changes, envChangedFullPolicyMsg)
		} else {
			changes = append(changes, envChangedAllowlistMsg)
		}
	}
	if len(changes) == 0 {
		return legacyFallbackNotice
	}
	return strings.Join(changes, "; ")
}
