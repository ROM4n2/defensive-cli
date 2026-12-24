package reuse

import (
	"runtime"
	"sort"
	"strings"
)

// AuditedNoiseEnvKeys are terminal/session display variables that do not alter
// test semantics. Every other environment variable stays in the default cache key.
var AuditedNoiseEnvKeys = []string{
	"PWD",
	"OLDPWD",
	"SHLVL",
	"TERM",
	"TERM_PROGRAM",
	"TERM_PROGRAM_VERSION",
	"WT_SESSION",
	"WT_PROFILE_ID",
	"COLORTERM",
	"LINES",
	"COLUMNS",
	"PS1",
	"_",
}

// MandatoryEnvKey reports whether an env key controls toolchain or CI behavior
// and therefore can never be excluded by an explicit [tests.cache].env_keys allowlist.
func MandatoryEnvKey(name string) bool {
	upper := strings.ToUpper(name)
	if strings.HasPrefix(upper, "GO") || strings.HasPrefix(upper, "CGO") {
		return true
	}
	switch upper {
	case "CC", "CXX", "CI", "GITHUB_ACTIONS", "TF_BUILD", "BUILD_BUILDID":
		return true
	default:
		return false
	}
}

// NormalizeEnv filters env using the explicit allowlist when non-empty, or the
// audited terminal-noise denylist when empty.
func NormalizeEnv(env, allowlist []string) []string {
	return NormalizeEnvWithMode(env, allowlist, len(allowlist) > 0)
}

// NormalizeEnvWithMode distinguishes omitted env_keys (denylist mode) from an
// explicit empty env_keys = [] (allowlist mode keeping only mandatory keys).
func NormalizeEnvWithMode(env, allowlist []string, allowlistSet bool) []string {
	return normalizeEnvForOS(env, allowlist, allowlistSet, runtime.GOOS == "windows")
}

func normalizeEnvForOS(env, allowlist []string, allowlistSet, caseInsensitive bool) []string {
	normKey := func(name string) string {
		if caseInsensitive {
			return strings.ToUpper(name)
		}
		return name
	}
	noiseSet := make(map[string]bool, len(AuditedNoiseEnvKeys))
	for _, key := range AuditedNoiseEnvKeys {
		noiseSet[normKey(key)] = true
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
		if allowlistSet {
			if MandatoryEnvKey(name) || allowSet[normKey(name)] {
				out = append(out, entry)
			}
			continue
		}
		if !noiseSet[normKey(name)] {
			out = append(out, entry)
		}
	}
	sort.Strings(out)
	return out
}

// FingerprintWithAllowlist computes the canonical toolchain/command/env fingerprint
// using the single NormalizeEnvWithMode rule for both full-suite and unit caches.
func FingerprintWithAllowlist(candidates []Candidate, tools any, env, allowlist []string, allowlistSet bool) string {
	return Fingerprint(candidates, tools, NormalizeEnvWithMode(env, allowlist, allowlistSet))
}
