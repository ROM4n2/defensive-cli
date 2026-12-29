package reuse

import (
	"reflect"
	"strings"
	"testing"
)

func TestFingerprintWithPartsMatchesFullHashAndIsDeterministic(t *testing.T) {
	baseEnv := []string{"PATH=/bin", "FOO=bar", "GOFLAGS=-mod=readonly"}
	allow := []string{"FOO", "BAR"}

	goCands := []Candidate{{Argv: []string{"go", "test", "-count=1", "./..."}, Label: "all"}}
	goTools := map[string]string{"goversion": "go1.24.0"}
	for _, set := range []bool{false, true} {
		want := FingerprintWithAllowlist(goCands, goTools, baseEnv, allow, set)
		got1, parts1 := GoFingerprintWithParts(goCands, goTools, baseEnv, allow, set)
		got2, parts2 := GoFingerprintWithParts(goCands, goTools, baseEnv, allow, set)
		if got1 != want || got2 != want {
			t.Fatalf("go allowlistSet=%v: got %q/%q, want %q", set, got1, got2, want)
		}
		if !parts1.Complete() || !reflect.DeepEqual(parts1, parts2) {
			t.Fatalf("go parts allowlistSet=%v not complete/deterministic: %+v vs %+v", set, parts1, parts2)
		}
	}

	nodeCmd := []string{"npm", "test"}
	nodeTools := NodeToolInputs{
		Adapter:       "vitest",
		NodeVersion:   "v22.0.0",
		RunnerVersion: "3.0.0",
		PackageJSON:   "pkg-hash",
		ConfigBlobs:   map[string]string{"vitest.config.ts": "cfg-hash"},
	}
	for _, set := range []bool{false, true} {
		want := NodeFingerprintWithAllowlist(nodeCmd, nodeTools, baseEnv, allow, set)
		got1, parts1 := NodeFingerprintWithParts(nodeCmd, nodeTools, baseEnv, allow, set)
		got2, parts2 := NodeFingerprintWithParts(nodeCmd, nodeTools, baseEnv, allow, set)
		if got1 != want || got2 != want {
			t.Fatalf("node allowlistSet=%v: got %q/%q, want %q", set, got1, got2, want)
		}
		if !parts1.Complete() || !reflect.DeepEqual(parts1, parts2) {
			t.Fatalf("node parts allowlistSet=%v not complete/deterministic: %+v vs %+v", set, parts1, parts2)
		}
	}

	pyCmd := []string{"pytest", "-q"}
	pyTools := PythonToolInputs{
		PythonVersion: "Python 3.12.0",
		PytestVersion: "pytest 8.3.0",
		ConfigBlobs:   map[string]string{"pyproject.toml": "py-hash"},
	}
	for _, set := range []bool{false, true} {
		want := PythonFingerprintWithAllowlist(pyCmd, pyTools, baseEnv, allow, set)
		got1, parts1 := PythonFingerprintWithParts(pyCmd, pyTools, baseEnv, allow, set)
		got2, parts2 := PythonFingerprintWithParts(pyCmd, pyTools, baseEnv, allow, set)
		if got1 != want || got2 != want {
			t.Fatalf("python allowlistSet=%v: got %q/%q, want %q", set, got1, got2, want)
		}
		if !parts1.Complete() || !reflect.DeepEqual(parts1, parts2) {
			t.Fatalf("python parts allowlistSet=%v not complete/deterministic: %+v vs %+v", set, parts1, parts2)
		}
	}
}

func TestFingerprintWithPartsFullEnvPreservesArbitraryKeys(t *testing.T) {
	cands := []Candidate{{Argv: []string{"go", "test", "./..."}, Label: "all"}}
	envA := []string{"PATH=/bin", "ARBITRARY_KEY=alpha"}
	envB := []string{"PATH=/bin", "ARBITRARY_KEY=beta"}

	fpA, partsA := GoFingerprintWithParts(cands, "tools", envA, nil, false)
	fpB, partsB := GoFingerprintWithParts(cands, "tools", envB, nil, false)
	if fpA == fpB || partsA.EnvHash == partsB.EnvHash {
		t.Fatalf("full-env mode must hash arbitrary keys: fpA=%s fpB=%s", fpA, fpB)
	}
	if partsA.Policy != EnvPolicyFull || partsB.Policy != EnvPolicyFull {
		t.Fatalf("expected full policy, got %q / %q", partsA.Policy, partsB.Policy)
	}
	msg := DescribeFingerprintChange(partsA, partsB, false)
	want := envChangedFullPolicyMsg + " (categories: other)"
	if msg != want {
		t.Fatalf("got %q, want %q", msg, want)
	}
}

func TestDescribeFingerprintChangeComponentsLeakFreeAndBounded(t *testing.T) {
	secretKey := "DFS_SECRET_TOKEN_KEY"
	secretVal := "super-secret-value-12345"

	baseCmd := []string{"pytest", "-q"}
	baseTools := PythonToolInputs{PythonVersion: "3.12", PytestVersion: "8.3"}
	baseEnv := []string{"PATH=/bin", secretKey + "=old"}

	_, baseFull := PythonFingerprintWithParts(baseCmd, baseTools, baseEnv, nil, false)
	_, baseAllow := PythonFingerprintWithParts(baseCmd, baseTools, baseEnv, []string{secretKey}, true)

	_, cmdChanged := PythonFingerprintWithParts([]string{"pytest", "-x"}, baseTools, baseEnv, nil, false)
	_, toolChanged := PythonFingerprintWithParts(baseCmd, PythonToolInputs{PythonVersion: "3.13", PytestVersion: "8.3"}, baseEnv, nil, false)
	_, policyKeysChanged := PythonFingerprintWithParts(baseCmd, baseTools, baseEnv, []string{secretKey, "EXTRA"}, true)
	_, envFullChanged := PythonFingerprintWithParts(baseCmd, baseTools, []string{"PATH=/bin", secretKey + "=" + secretVal}, nil, false)
	_, envAllowChanged := PythonFingerprintWithParts(baseCmd, baseTools, []string{"PATH=/bin", secretKey + "=" + secretVal}, []string{secretKey}, true)
	_, allChanged := PythonFingerprintWithParts([]string{"pytest", "-x"}, PythonToolInputs{PythonVersion: "3.13", PytestVersion: "8.3"}, []string{"PATH=/bin", secretKey + "=" + secretVal}, []string{secretKey}, true)
	allCatsEnv := []string{
		"PATH=/bin2",
		"LANG=fr_FR.UTF-8",
		"CI=true",
		"HOME=/other",
		"TERM=dumb",
		"CLAUDECODE=1",
		secretKey + "=" + secretVal,
	}
	_, allCatsChanged := PythonFingerprintWithParts([]string{"pytest", "-x"}, PythonToolInputs{PythonVersion: "3.13", PytestVersion: "8.3"}, allCatsEnv, nil, false)
	allCatsPolicyChanged := allCatsChanged
	allCatsPolicyChanged.Policy = EnvPolicyAllowlist
	allCatsPolicyChanged.PolicyHash = "different-policy-hash"

	cases := []struct {
		name       string
		old, cur   FingerprintParts
		envKeysSet bool
		want       string
	}{
		{
			name:       "legacy-full",
			old:        FingerprintParts{},
			cur:        baseFull,
			envKeysSet: false,
			want:       "impact baseline fingerprint changed (full-env policy; review and set [tests.cache].env_keys to stabilize across sessions)",
		},
		{
			name:       "legacy-allowlist",
			old:        FingerprintParts{},
			cur:        baseAllow,
			envKeysSet: true,
			want:       "impact baseline fingerprint changed",
		},
		{
			name:       "command-only",
			old:        baseFull,
			cur:        cmdChanged,
			envKeysSet: false,
			want:       "test command changed",
		},
		{
			name:       "tools-only",
			old:        baseFull,
			cur:        toolChanged,
			envKeysSet: false,
			want:       "toolchain inputs changed",
		},
		{
			name:       "allowlist-keys-changed",
			old:        baseAllow,
			cur:        policyKeysChanged,
			envKeysSet: true,
			want:       "env_keys policy changed",
		},
		{
			name:       "env-full",
			old:        baseFull,
			cur:        envFullChanged,
			envKeysSet: false,
			want:       "env changed under full-env policy; review and set [tests.cache].env_keys to stabilize across sessions (categories: other)",
		},
		{
			name:       "env-allowlist",
			old:        baseAllow,
			cur:        envAllowChanged,
			envKeysSet: true,
			want:       "env changed under [tests.cache].env_keys allowlist (categories: other)",
		},
		{
			name:       "policy-switch-full-to-allowlist",
			old:        baseFull,
			cur:        baseAllow,
			envKeysSet: true,
			want:       "env_keys policy changed; env changed under [tests.cache].env_keys allowlist (categories: toolchain)",
		},
		{
			name:       "all-four-full-env",
			old:        baseFull,
			cur:        allChanged,
			envKeysSet: false,
			want:       "test command changed; toolchain inputs changed; env_keys policy changed; env changed under full-env policy (categories: other, toolchain)",
		},
		{
			name:       "all-four-all-seven-categories-bounded",
			old:        baseFull,
			cur:        allCatsPolicyChanged,
			envKeysSet: false,
			want:       "test command changed; toolchain inputs changed; env_keys policy changed; env changed under full-env policy (categories: agent_harness, ci, locale, os_system, other, shell_terminal, toolchain)",
		},
		{
			name:       "all-four-all-seven-categories-allowlist-bounded",
			old:        baseFull,
			cur:        allCatsPolicyChanged,
			envKeysSet: true,
			want:       "test command changed; toolchain inputs changed; env_keys policy changed; env changed under env_keys allowlist (categories: agent_harness, ci, locale, os_system, other, shell_terminal, toolchain)",
		},
		{
			name:       "identical-parts-fallback",
			old:        baseFull,
			cur:        baseFull,
			envKeysSet: false,
			want:       "impact baseline fingerprint changed",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DescribeFingerprintChange(tc.old, tc.cur, tc.envKeysSet)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			if len(got) > 200 {
				t.Fatalf("diagnostic exceeds 200-byte telemetry limit (%d B): %q", len(got), got)
			}
			if strings.Contains(got, "/") {
				t.Fatalf("diagnostic contains '/' which triggers path redaction: %q", got)
			}
			if strings.Contains(got, secretKey) || strings.Contains(got, secretVal) || strings.Contains(got, "EXTRA") {
				t.Fatalf("diagnostic leaked raw env name or value: %q", got)
			}
		})
	}
}
