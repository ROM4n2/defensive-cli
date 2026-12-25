package reuse

import (
	"slices"
	"testing"
)

func TestMandatoryEnvKeyIncludesNodeAndLocaleKeys(t *testing.T) {
	mustKeep := []string{
		"NODE_ENV",
		"NODE_OPTIONS",
		"NODE_PATH",
		"VITEST",
		"JEST_WORKER_ID",
		"TZ",
		"LC_ALL",
		"LANG",
	}
	env := []string{
		"NODE_ENV=test",
		"NODE_OPTIONS=--max-old-space-size=4096",
		"NODE_PATH=/app/node_modules",
		"VITEST=true",
		"JEST_WORKER_ID=1",
		"TZ=UTC",
		"LC_ALL=C",
		"LANG=C.UTF-8",
		"UNRELATED_NOISE=abc",
	}
	for _, key := range mustKeep {
		if !MandatoryEnvKey(key) {
			t.Fatalf("MandatoryEnvKey(%q) must be true (#103)", key)
		}
	}
	// Explicit empty allowlist env_keys = [] must still keep every mandatory key.
	got := NormalizeEnvWithMode(env, nil, true)
	for _, entry := range env[:len(env)-1] {
		if !slices.Contains(got, entry) {
			t.Fatalf("empty allowlist dropped mandatory entry %q: %v", entry, got)
		}
	}
	if slices.Contains(got, "UNRELATED_NOISE=abc") {
		t.Fatalf("empty allowlist kept non-mandatory entry: %v", got)
	}
}

func TestNodeFingerprintWithAllowlistSensitivity(t *testing.T) {
	cmd := []string{"npm", "test", "--silent"}
	baseTools := NodeToolInputs{
		Adapter:       "vitest",
		NodeVersion:   "v22.11.0",
		RunnerVersion: "2.1.4",
		PackageJSON:   "pkg-hash-1",
		LockfileName:  "pnpm-lock.yaml",
		LockfileHash:  "lock-hash-1",
		ConfigBlobs:   map[string]string{"vitest.config.ts": "cfg-1"},
	}
	baseEnv := []string{"WT_SESSION=1", "TERM=xterm", "PWD=/repo", "NODE_ENV=test"}
	noisyEnv := []string{"WT_SESSION=2", "TERM=dumb", "PWD=/other", "NODE_ENV=test"}
	switchedEnv := []string{"WT_SESSION=1", "TERM=xterm", "PWD=/repo", "NODE_ENV=production"}

	fpBase := NodeFingerprintWithAllowlist(cmd, baseTools, baseEnv, nil, false)
	fpRepeat := NodeFingerprintWithAllowlist(cmd, baseTools, baseEnv, nil, false)
	if fpBase == "" || fpBase != fpRepeat {
		t.Fatalf("fingerprint must be deterministic and non-empty: %q vs %q", fpBase, fpRepeat)
	}
	fpTermChange := NodeFingerprintWithAllowlist(cmd, baseTools, noisyEnv, nil, false)
	if fpTermChange == fpBase {
		t.Fatalf("default full-env policy (#115) must bust fingerprint on TERM/WT_SESSION change: base=%s noisy=%s", fpBase, fpTermChange)
	}
	fpAllowBase := NodeFingerprintWithAllowlist(cmd, baseTools, baseEnv, nil, true)
	fpAllowNoisy := NodeFingerprintWithAllowlist(cmd, baseTools, noisyEnv, nil, true)
	if fpAllowNoisy != fpAllowBase {
		t.Fatalf("explicit env_keys=[] allowlist should ignore non-mandatory terminal vars: base=%s noisy=%s", fpAllowBase, fpAllowNoisy)
	}
	fpEnvSwitch := NodeFingerprintWithAllowlist(cmd, baseTools, switchedEnv, nil, true)
	if fpEnvSwitch == fpAllowBase {
		t.Fatalf("NODE_ENV change must bust fingerprint even with env_keys=[] (#103)")
	}

	mutations := []struct {
		name   string
		mutate func(*NodeToolInputs)
	}{
		{"node-version", func(in *NodeToolInputs) { in.NodeVersion = "v22.12.0" }},
		{"runner-version", func(in *NodeToolInputs) { in.RunnerVersion = "2.1.5" }},
		{"package-json", func(in *NodeToolInputs) { in.PackageJSON = "pkg-hash-2" }},
		{"lockfile-hash", func(in *NodeToolInputs) { in.LockfileHash = "lock-hash-2" }},
		{"config-blob", func(in *NodeToolInputs) { in.ConfigBlobs = map[string]string{"vitest.config.ts": "cfg-2"} }},
	}
	for _, tc := range mutations {
		t.Run(tc.name, func(t *testing.T) {
			mut := baseTools
			mut.ConfigBlobs = map[string]string{"vitest.config.ts": "cfg-1"}
			tc.mutate(&mut)
			fpMut := NodeFingerprintWithAllowlist(cmd, mut, baseEnv, nil, false)
			if fpMut == fpBase {
				t.Fatalf("expected fingerprint change on %s mutation", tc.name)
			}
		})
	}
}
