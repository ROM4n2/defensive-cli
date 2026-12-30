package reuse

import (
	"slices"
	"strings"
	"testing"
)

func envKeys(entries []string) []string {
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		k, _, _ := strings.Cut(entry, "=")
		out = append(out, k)
	}
	return out
}

func TestStrictEnvFilterAndNormalize(t *testing.T) {
	base := []string{
		"PATH=bin",
		"SYSTEMROOT=sys",
		"TEMP=tmp",
		"USERPROFILE=profile",
		"HOME=home",
		"GOARCH=amd64",
		"CGO_ENABLED=0",
		"NODE_ENV=test",
		"PYTHONPATH=src",
		"VIRTUAL_ENV=venv",
		"TZ=UTC",
		"CI=",
		"ANTIGRAVITY_SESSION=sess-1",
		"AGY_TOKEN=tok-1",
		"CLAUDECODE=1",
		"MCP_SERVER_ID=mcp-1",
		"WT_SESSION=wt-1",
		"TERM_PROGRAM=vscode",
		"=D:=work",
		"UNDECLARED_VAR=alpha",
		"MY_FLAG=enabled",
	}

	t.Run("windows case-insensitive strips noise and keeps essentials", func(t *testing.T) {
		filtered := filterStrictEnvForOS(base, []string{"my_flag"}, true)
		keys := envKeys(filtered)
		for _, want := range []string{"PATH", "SYSTEMROOT", "TEMP", "USERPROFILE", "HOME", "GOARCH", "CGO_ENABLED", "NODE_ENV", "PYTHONPATH", "VIRTUAL_ENV", "TZ", "CI", "MY_FLAG"} {
			if !slices.Contains(keys, want) {
				t.Errorf("missing kept key %q in %v", want, keys)
			}
		}
		for _, drop := range []string{"ANTIGRAVITY_SESSION", "AGY_TOKEN", "CLAUDECODE", "MCP_SERVER_ID", "WT_SESSION", "TERM_PROGRAM", "UNDECLARED_VAR"} {
			if slices.Contains(keys, drop) {
				t.Errorf("noise key %q leaked in %v", drop, keys)
			}
		}
		for _, entry := range filtered {
			if strings.HasPrefix(entry, "=") {
				t.Errorf("hidden drive-dir entry leaked: %q", entry)
			}
		}

		// Case-only difference + duplicate key on Windows: last entry wins and normalizes identically.
		envA := []string{"Path=bin", "my_flag=old", "MY_FLAG=new", "ANTIGRAVITY_SESSION=s1", "UNDECLARED_VAR=1"}
		envB := []string{"PATH=bin", "my_flag=new", "ANTIGRAVITY_SESSION=s2", "UNDECLARED_VAR=2"}
		normA := normalizeStrictEnvForOS(envA, []string{"MY_FLAG"}, true)
		normB := normalizeStrictEnvForOS(envB, []string{"my_flag"}, true)
		if !slices.Equal(normA, normB) {
			t.Fatalf("windows strict normalization mismatch:\nA=%v\nB=%v", normA, normB)
		}
		filtA := filterStrictEnvForOS(envA, []string{"MY_FLAG"}, true)
		if !slices.Contains(filtA, "MY_FLAG=new") || slices.Contains(filtA, "my_flag=old") {
			t.Fatalf("expected last duplicate to win, got %v", filtA)
		}
	})

	t.Run("unix case-sensitive filtering", func(t *testing.T) {
		filtered := filterStrictEnvForOS(base, []string{"my_flag"}, false)
		keys := envKeys(filtered)
		if slices.Contains(keys, "MY_FLAG") {
			t.Fatalf("unix allowlist must be case-sensitive, got %v", keys)
		}
		if slices.Contains(keys, "ANTIGRAVITY_SESSION") || slices.Contains(keys, "UNDECLARED_VAR") {
			t.Fatalf("noise leaked on unix: %v", keys)
		}
		if !slices.Contains(keys, "PATH") || !slices.Contains(keys, "HOME") || !slices.Contains(keys, "GOARCH") {
			t.Fatalf("missing essential unix keys: %v", keys)
		}
	})
}

func TestStrictEnvPolicyIsolationAndDiagnostics(t *testing.T) {
	candidates := []Candidate{{Argv: []string{"go", "test", "./..."}, Label: ""}}
	tools := []any{"go1.26"}
	envBase := []string{"PATH=bin", "TEMP=tmp", "GOARCH=amd64", "MY_FLAG=v1", "ANTIGRAVITY_SESSION=s1", "UNDECLARED=a"}
	envNoisy := []string{"PATH=bin", "TEMP=tmp", "GOARCH=amd64", "MY_FLAG=v1", "ANTIGRAVITY_SESSION=s2", "UNDECLARED=b"}
	envFlagChanged := []string{"PATH=bin", "TEMP=tmp", "GOARCH=amd64", "MY_FLAG=v2", "ANTIGRAVITY_SESSION=s2", "UNDECLARED=b"}

	goFull, partsFull := GoFingerprintWithOptions(candidates, tools, envBase, EnvPolicyOptions{})
	goAllow, partsAllow := GoFingerprintWithOptions(candidates, tools, envBase, EnvPolicyOptions{Allowlist: []string{"MY_FLAG"}, AllowlistSet: true})
	goStrict, partsStrict := GoFingerprintWithOptions(candidates, tools, envBase, EnvPolicyOptions{Allowlist: []string{"MY_FLAG"}, AllowlistSet: true, StrictEnv: true})
	if goFull == goAllow || goFull == goStrict || goAllow == goStrict {
		t.Fatalf("policy domains must not collide: full=%s allow=%s strict=%s", goFull, goAllow, goStrict)
	}
	if partsFull.Policy != EnvPolicyFull || partsAllow.Policy != EnvPolicyAllowlist || partsStrict.Policy != EnvPolicyStrict {
		t.Fatalf("unexpected policy names: %q %q %q", partsFull.Policy, partsAllow.Policy, partsStrict.Policy)
	}

	// Noise variables do not bust strict fingerprint.
	goStrictNoisy, _ := GoFingerprintWithOptions(candidates, tools, envNoisy, EnvPolicyOptions{Allowlist: []string{"MY_FLAG"}, AllowlistSet: true, StrictEnv: true})
	if goStrict != goStrictNoisy {
		t.Fatalf("strict_env Go fingerprint must ignore undeclared noise: %s != %s", goStrict, goStrictNoisy)
	}

	// Declared env_keys change busts strict fingerprint with strict_env diagnostic.
	goStrictFlag, partsStrictFlag := GoFingerprintWithOptions(candidates, tools, envFlagChanged, EnvPolicyOptions{Allowlist: []string{"MY_FLAG"}, AllowlistSet: true, StrictEnv: true})
	if goStrict == goStrictFlag {
		t.Fatal("declared env_keys change must bust strict_env fingerprint")
	}
	if msg := DescribeFingerprintChange(partsStrict, partsStrictFlag, true); !strings.Contains(msg, "env changed under [tests.cache].strict_env") {
		t.Fatalf("unexpected strict env change diagnostic: %q", msg)
	}

	// Changing env_keys list under strict_env reports policy change.
	goStrictKeys, partsStrictKeys := GoFingerprintWithOptions(candidates, tools, envBase, EnvPolicyOptions{Allowlist: []string{"MY_FLAG", "OTHER"}, AllowlistSet: true, StrictEnv: true})
	if goStrict == goStrictKeys {
		t.Fatal("allowlist change under strict_env must bust fingerprint")
	}
	if msg := DescribeFingerprintChange(partsStrict, partsStrictKeys, true); !strings.Contains(msg, "env_keys policy changed") {
		t.Fatalf("unexpected strict policy change diagnostic: %q", msg)
	}

	// Node & Python cross-variant parity.
	nodeTools := NodeToolInputs{Adapter: "vitest", NodeVersion: "22.0.0", RunnerVersion: "3.0.0", PackageJSON: "pkg"}
	n1, _ := NodeFingerprintWithOptions([]string{"npx", "vitest", "run"}, nodeTools, envBase, EnvPolicyOptions{Allowlist: []string{"MY_FLAG"}, StrictEnv: true})
	n2, _ := NodeFingerprintWithOptions([]string{"npx", "vitest", "run"}, nodeTools, envNoisy, EnvPolicyOptions{Allowlist: []string{"MY_FLAG"}, StrictEnv: true})
	n3, _ := NodeFingerprintWithOptions([]string{"npx", "vitest", "run"}, nodeTools, envFlagChanged, EnvPolicyOptions{Allowlist: []string{"MY_FLAG"}, StrictEnv: true})
	if n1 == "" || n1 != n2 || n1 == n3 {
		t.Fatalf("unexpected Node strict_env parity: n1=%s n2=%s n3=%s", n1, n2, n3)
	}

	pyTools := PythonToolInputs{PythonVersion: "3.12", PytestVersion: "8.0"}
	p1, _ := PythonFingerprintWithOptions([]string{"pytest", "-q"}, pyTools, envBase, EnvPolicyOptions{Allowlist: []string{"MY_FLAG"}, StrictEnv: true})
	p2, _ := PythonFingerprintWithOptions([]string{"pytest", "-q"}, pyTools, envNoisy, EnvPolicyOptions{Allowlist: []string{"MY_FLAG"}, StrictEnv: true})
	p3, _ := PythonFingerprintWithOptions([]string{"pytest", "-q"}, pyTools, envFlagChanged, EnvPolicyOptions{Allowlist: []string{"MY_FLAG"}, StrictEnv: true})
	if p1 == "" || p1 != p2 || p1 == p3 {
		t.Fatalf("unexpected Python strict_env parity: p1=%s p2=%s p3=%s", p1, p2, p3)
	}
}
