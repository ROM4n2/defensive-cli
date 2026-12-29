package reuse

import (
	"runtime"
	"sort"
	"strings"
)

const (
	// GoEnvPolicyDomain versions the Go env normalization policy so keys from
	// earlier normalization rules (including Windows key-case changes) never collide.
	GoEnvPolicyDomain = "dfs-cli-go-env-policy-v3"
	// NodeEnvPolicyDomain versions the Node env normalization policy.
	NodeEnvPolicyDomain = "dfs-cli-node-env-policy-v3"
	// PythonEnvPolicyDomain versions the Python env normalization policy.
	PythonEnvPolicyDomain = "dfs-cli-python-env-policy-v3"
)

// MandatoryEnvKey reports whether an env key controls toolchain or CI behavior
// and therefore can never be excluded by an explicit [tests.cache].env_keys allowlist.
func MandatoryEnvKey(name string) bool {
	upper := strings.ToUpper(name)
	if strings.HasPrefix(upper, "GO") || strings.HasPrefix(upper, "CGO") ||
		strings.HasPrefix(upper, "PYTHON") || strings.HasPrefix(upper, "PYTEST_") ||
		strings.HasPrefix(upper, "CONDA_") {
		return true
	}
	switch upper {
	case "CC", "CXX", "CI", "GITHUB_ACTIONS", "TF_BUILD", "BUILD_BUILDID",
		"NODE_ENV", "NODE_OPTIONS", "NODE_PATH", "VITEST", "JEST_WORKER_ID",
		"VIRTUAL_ENV", "UV_PROJECT_ENVIRONMENT",
		"TZ", "LC_ALL", "LANG":
		return true
	default:
		return false
	}
}

// canonicalizeEnvEntry uppercases only the env variable key when caseInsensitive
// is true (Windows), preserving values byte-exact and keeping hidden Windows
// drive-directory prefixes (e.g. "=d:=D:\\work" -> "=D:=D:\\work") intact.
func canonicalizeEnvEntry(entry string, caseInsensitive bool) string {
	if !caseInsensitive {
		return entry
	}
	if strings.HasPrefix(entry, "=") {
		name, val, found := strings.Cut(entry[1:], "=")
		if !found || name == "" {
			return entry
		}
		return "=" + strings.ToUpper(name) + "=" + val
	}
	name, val, found := strings.Cut(entry, "=")
	if !found || name == "" {
		return entry
	}
	return strings.ToUpper(name) + "=" + val
}

// envEntryKey extracts the key portion of an env entry, preserving Windows
// drive-directory prefixes (e.g. "=D:=D:\\work" -> "=D:").
func envEntryKey(entry string) string {
	if strings.HasPrefix(entry, "=") {
		if name, _, found := strings.Cut(entry[1:], "="); found && name != "" {
			return "=" + name
		}
		return "="
	}
	if name, _, found := strings.Cut(entry, "="); found {
		return name
	}
	return ""
}

// NormalizeEnv filters env using the explicit allowlist when non-empty, or
// preserves every environment entry when empty.
func NormalizeEnv(env, allowlist []string) []string {
	return NormalizeEnvWithMode(env, allowlist, len(allowlist) > 0)
}

// NormalizeEnvWithMode distinguishes omitted env_keys (full environment) from an
// explicit empty env_keys = [] (allowlist mode keeping only mandatory keys).
func NormalizeEnvWithMode(env, allowlist []string, allowlistSet bool) []string {
	return normalizeEnvForOS(env, allowlist, allowlistSet, runtime.GOOS == "windows")
}

func normalizeEnvForOS(env, allowlist []string, allowlistSet, caseInsensitive bool) []string {
	if !allowlistSet {
		// Even terminal/display variables may control real test behavior.
		// Preserve every entry (including Windows drive-directory entries),
		// canonicalizing keys to uppercase on case-insensitive Windows.
		out := make([]string, len(env))
		for i, entry := range env {
			out[i] = canonicalizeEnvEntry(entry, caseInsensitive)
		}
		sort.Strings(out)
		return out
	}
	normKey := func(name string) string {
		if caseInsensitive {
			return strings.ToUpper(name)
		}
		return name
	}
	allowSet := make(map[string]bool, len(allowlist))
	for _, key := range allowlist {
		allowSet[normKey(key)] = true
	}
	out := make([]string, 0, len(env))
	for _, entry := range env {
		name, _, found := strings.Cut(entry, "=")
		if !found || name == "" {
			continue
		}
		if MandatoryEnvKey(name) || allowSet[normKey(name)] {
			out = append(out, entry)
		}
	}
	sort.Strings(out)
	return out
}

// FingerprintWithAllowlist computes the canonical toolchain/command/env fingerprint
// using the single NormalizeEnvWithMode rule for both full-suite and unit caches.
func FingerprintWithAllowlist(candidates []Candidate, tools any, env, allowlist []string, allowlistSet bool) string {
	// Version the policy domain, including explicit declarations. Old keys
	// produced under earlier normalization rules cannot authorize reuse.
	_, policy := policySpec(GoEnvPolicyDomain, allowlist, allowlistSet)
	return Fingerprint(candidates, []any{policy, tools}, NormalizeEnvWithMode(env, allowlist, allowlistSet))
}
