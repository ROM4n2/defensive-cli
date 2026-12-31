package reuse

import (
	"runtime"
	"sort"
	"strings"
)

// EnvPolicyStrict marks Bazel/Turborepo-style strict environment parity where
// undeclared ambient variables are stripped from both the cache fingerprint
// and the test subprocess environment.
const EnvPolicyStrict = "strict"

// EnvPolicyOptions configures environment normalization and policy hashing
// across Go, Node, and Python adapters.
type EnvPolicyOptions struct {
	Allowlist    []string
	AllowlistSet bool
	StrictEnv    bool
}

var strictOSSafeKeys = map[string]bool{
	// Cross-platform execution essentials.
	"PATH":            true,
	"PATHEXT":         true,
	"HOME":            true,
	"USER":            true,
	"LOGNAME":         true,
	"USERNAME":        true,
	"TMP":             true,
	"TEMP":            true,
	"TMPDIR":          true,
	"XDG_CACHE_HOME":  true,
	"XDG_CONFIG_HOME": true,
	"XDG_DATA_HOME":   true,
	"XDG_STATE_HOME":  true,
	"SSL_CERT_FILE":   true,
	"SSL_CERT_DIR":    true,
	// Windows Win32 / runtime essentials.
	"SYSTEMROOT":             true,
	"WINDIR":                 true,
	"SYSTEMDRIVE":            true,
	"COMSPEC":                true,
	"USERPROFILE":            true,
	"HOMEDRIVE":              true,
	"HOMEPATH":               true,
	"APPDATA":                true,
	"LOCALAPPDATA":           true,
	"PROGRAMDATA":            true,
	"PROGRAMFILES":           true,
	"PROGRAMFILES(X86)":      true,
	"PROGRAMW6432":           true,
	"COMMONPROGRAMFILES":     true,
	"COMMONPROGRAMFILES(X86)": true,
	"OS":                     true,
	"NUMBER_OF_PROCESSORS":   true,
	"PROCESSOR_ARCHITECTURE": true,
}

// StrictBaseEnvKey reports whether name is kept automatically in strict_env
// mode (mandatory toolchain/CI/locale keys plus minimal OS runtime essentials).
func StrictBaseEnvKey(name string) bool {
	if MandatoryEnvKey(name) {
		return true
	}
	return strictOSSafeKeys[strings.ToUpper(name)]
}

func makeAllowSet(allowlist []string, caseInsensitive bool) map[string]bool {
	out := make(map[string]bool, len(allowlist))
	for _, key := range allowlist {
		if caseInsensitive {
			out[strings.ToUpper(key)] = true
		} else {
			out[key] = true
		}
	}
	return out
}

func strictEnvIncluded(name string, allowSet map[string]bool, caseInsensitive bool) bool {
	if name == "" || strings.HasPrefix(name, "=") {
		return false
	}
	if StrictBaseEnvKey(name) {
		return true
	}
	if caseInsensitive {
		return allowSet[strings.ToUpper(name)]
	}
	return allowSet[name]
}

// FilterStrictEnv filters ambient env to the exact set allowed under strict_env
// mode, preserving original key casing and letting the last duplicate win on
// case-insensitive platforms (Windows).
func FilterStrictEnv(env, allowlist []string) []string {
	return filterStrictEnvForOS(env, allowlist, runtime.GOOS == "windows")
}

func filterStrictEnvForOS(env, allowlist []string, caseInsensitive bool) []string {
	allowSet := makeAllowSet(allowlist, caseInsensitive)
	lastIdx := make(map[string]int, len(env))
	kept := make([]string, 0, len(env))
	for _, entry := range env {
		name, _, found := strings.Cut(entry, "=")
		if !found || !strictEnvIncluded(name, allowSet, caseInsensitive) {
			continue
		}
		canon := name
		if caseInsensitive {
			canon = strings.ToUpper(name)
		}
		if prev, exists := lastIdx[canon]; exists {
			kept[prev] = entry
			continue
		}
		lastIdx[canon] = len(kept)
		kept = append(kept, entry)
	}
	return kept
}

func normalizeStrictEnvForOS(env, allowlist []string, caseInsensitive bool) []string {
	filtered := filterStrictEnvForOS(env, allowlist, caseInsensitive)
	out := make([]string, len(filtered))
	for i, entry := range filtered {
		out[i] = canonicalizeEnvEntry(entry, caseInsensitive)
	}
	sort.Strings(out)
	return out
}

// NormalizeEnvWithOptions normalizes ambient env using the configured policy.
// When opts.StrictEnv is true, it hashes the exact same entries returned by
// FilterStrictEnv (canonicalizing keys on Windows) so runtime and hash match.
func NormalizeEnvWithOptions(env []string, opts EnvPolicyOptions) []string {
	if !opts.StrictEnv {
		return NormalizeEnvWithMode(env, opts.Allowlist, opts.AllowlistSet)
	}
	return normalizeStrictEnvForOS(env, opts.Allowlist, runtime.GOOS == "windows")
}

func policySpecWithOptions(domain string, opts EnvPolicyOptions) (string, []any) {
	if opts.StrictEnv {
		keys := make([]string, len(opts.Allowlist))
		copy(keys, opts.Allowlist)
		sort.Strings(keys)
		return EnvPolicyStrict, []any{domain, EnvPolicyStrict, keys}
	}
	return policySpec(domain, opts.Allowlist, opts.AllowlistSet)
}

// GoFingerprintWithOptions computes the Go fingerprint and leak-free diagnostic
// component hashes under full, allowlist, or strict_env policy.
func GoFingerprintWithOptions(candidates []Candidate, tools any, env []string, opts EnvPolicyOptions) (string, FingerprintParts) {
	normEnv := NormalizeEnvWithOptions(env, opts)
	policyMode, policy := policySpecWithOptions(GoEnvPolicyDomain, opts)
	fp := Fingerprint(candidates, []any{policy, tools}, normEnv)
	if fp == "" {
		return "", FingerprintParts{}
	}
	pairs := make([]any, len(candidates))
	for i, c := range candidates {
		pairs[i] = []any{c.Argv, c.Label}
	}
	envDigests, envNames := ComputeEnvKeyDigests(normEnv)
	return fp, FingerprintParts{
		Policy:            policyMode,
		PolicyHash:        hashJSON(policy),
		CommandHash:       hashJSON(pairs),
		ToolsHash:         hashJSON([]any{runtime.GOOS, runtime.GOARCH, tools}),
		EnvHash:           hashJSON(normEnv),
		EnvCategoryHashes: ComputeEnvCategoryHashes(normEnv),
		EnvKeyDigests:     envDigests,
		EnvKeyNames:       envNames,
	}
}

// NodeFingerprintWithOptions computes the Node fingerprint and leak-free
// diagnostic component hashes under full, allowlist, or strict_env policy.
func NodeFingerprintWithOptions(command []string, tools NodeToolInputs, env []string, opts EnvPolicyOptions) (string, FingerprintParts) {
	normEnv := NormalizeEnvWithOptions(env, opts)
	policyMode, policy := policySpecWithOptions(NodeEnvPolicyDomain, opts)
	fp := nodeFingerprintFor(command, tools, normEnv, policy)
	if fp == "" {
		return "", FingerprintParts{}
	}
	envDigests, envNames := ComputeEnvKeyDigests(normEnv)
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
		EnvKeyDigests:     envDigests,
		EnvKeyNames:       envNames,
	}
}

// PythonFingerprintWithOptions computes the Python fingerprint and leak-free
// diagnostic component hashes under full, allowlist, or strict_env policy.
func PythonFingerprintWithOptions(command []string, tools PythonToolInputs, env []string, opts EnvPolicyOptions) (string, FingerprintParts) {
	normEnv := NormalizeEnvWithOptions(env, opts)
	policyMode, policy := policySpecWithOptions(PythonEnvPolicyDomain, opts)
	fp := pythonFingerprintFor(command, tools, normEnv, policy)
	if fp == "" {
		return "", FingerprintParts{}
	}
	envDigests, envNames := ComputeEnvKeyDigests(normEnv)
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
		EnvKeyDigests:     envDigests,
		EnvKeyNames:       envNames,
	}
}
