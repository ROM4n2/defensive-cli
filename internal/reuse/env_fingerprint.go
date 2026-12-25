package reuse

import (
	"runtime"
	"sort"
	"strings"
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
		// Preserve every entry (including Windows drive-directory entries).
		out := append([]string(nil), env...)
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
	// produced with the implicit terminal-noise filter cannot authorize reuse,
	// even when the current environment happens to contain none of those keys.
	policy := []any{"dfs-cli-go-env-policy-v2", "full"}
	if allowlistSet {
		keys := append([]string(nil), allowlist...)
		sort.Strings(keys)
		policy = []any{"dfs-cli-go-env-policy-v2", "allowlist", keys}
	}
	return Fingerprint(candidates, []any{policy, tools}, NormalizeEnvWithMode(env, allowlist, allowlistSet))
}
