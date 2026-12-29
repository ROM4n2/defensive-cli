package reuse

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestClassifyEnvCategoryAndMandatoryAlignment(t *testing.T) {
	cases := map[string]string{
		"PATH":                   EnvCatToolchain,
		"GOPATH":                 EnvCatToolchain,
		"GOFLAGS":                EnvCatToolchain,
		"CGO_ENABLED":            EnvCatToolchain,
		"PYTHONPATH":             EnvCatToolchain,
		"PYTEST_ADDOPTS":         EnvCatToolchain,
		"VIRTUAL_ENV":            EnvCatToolchain,
		"CONDA_PREFIX":           EnvCatToolchain,
		"NODE_ENV":               EnvCatToolchain,
		"NPM_CONFIG_REGISTRY":    EnvCatToolchain,
		"CC":                     EnvCatToolchain,
		"LANG":                   EnvCatLocale,
		"LC_ALL":                 EnvCatLocale,
		"TZ":                     EnvCatLocale,
		"CI":                     EnvCatCI,
		"GITHUB_ACTIONS":         EnvCatCI,
		"RUNNER_OS":              EnvCatCI,
		"TF_BUILD":               EnvCatCI,
		"HOME":                   EnvCatOSSystem,
		"USERPROFILE":            EnvCatOSSystem,
		"SYSTEMROOT":             EnvCatOSSystem,
		"WINDIR":                 EnvCatOSSystem,
		"TMPDIR":                 EnvCatOSSystem,
		"=D:":                    EnvCatOSSystem,
		"TERM":                   EnvCatShellTerminal,
		"TERM_PROGRAM":           EnvCatShellTerminal,
		"WT_SESSION":             EnvCatShellTerminal,
		"SHLVL":                  EnvCatShellTerminal,
		"PWD":                    EnvCatShellTerminal,
		"ANTIGRAVITY_CLI_ALIAS":  EnvCatAgentHarness,
		"AGY_ACCOUNT":            EnvCatAgentHarness,
		"CLAUDECODE":             EnvCatAgentHarness,
		"CLAUDE_CODE_ENTRYPOINT": EnvCatAgentHarness,
		"CODEX_SANDBOX":          EnvCatAgentHarness,
		"CURSOR_TRACE_ID":        EnvCatAgentHarness,
		"SECRET_TOKEN_XYZ":       EnvCatOther,
		"ARBITRARY_KEY":          EnvCatOther,
		"MY_FLAG":                EnvCatOther,
	}
	for key, want := range cases {
		if got := ClassifyEnvCategory(key); got != want {
			t.Errorf("ClassifyEnvCategory(%q) = %q, want %q", key, got, want)
		}
	}
	// Every key forced by MandatoryEnvKey must land in toolchain, ci, or locale.
	mandatory := []string{
		"GOPATH", "CGO_ENABLED", "PYTHONPATH", "PYTEST_ADDOPTS", "CONDA_PREFIX",
		"CC", "CXX", "CI", "GITHUB_ACTIONS", "TF_BUILD", "BUILD_BUILDID",
		"NODE_ENV", "NODE_OPTIONS", "NODE_PATH", "VITEST", "JEST_WORKER_ID",
		"VIRTUAL_ENV", "UV_PROJECT_ENVIRONMENT", "TZ", "LC_ALL", "LANG",
	}
	for _, key := range mandatory {
		cat := ClassifyEnvCategory(key)
		if cat != EnvCatToolchain && cat != EnvCatCI && cat != EnvCatLocale {
			t.Errorf("mandatory key %q mapped to %q", key, cat)
		}
	}
}

func TestEnvCategoryHashesAdditionRemovalAndPrivacy(t *testing.T) {
	secretKey := "SECRET_TOKEN_XYZ"
	secretVal := "super-secret-value-123"

	baseEnv := []string{"PATH=/bin", "TERM=xterm", "LANG=C.UTF-8"}
	withSecret := []string{"PATH=/bin", "TERM=xterm", "LANG=C.UTF-8", secretKey + "=" + secretVal}

	cands := []Candidate{{Argv: []string{"go", "test", "./..."}, Label: "all"}}
	_, partsBase := GoFingerprintWithParts(cands, "go1.24", baseEnv, nil, false)
	_, partsSecret := GoFingerprintWithParts(cands, "go1.24", withSecret, nil, false)

	// Empty categories omitted on base, added on withSecret.
	if _, exists := partsBase.EnvCategoryHashes[EnvCatOther]; exists {
		t.Fatalf("expected empty 'other' category omitted: %+v", partsBase.EnvCategoryHashes)
	}
	if _, exists := partsSecret.EnvCategoryHashes[EnvCatOther]; !exists {
		t.Fatalf("expected 'other' category present when secret var added: %+v", partsSecret.EnvCategoryHashes)
	}

	// Privacy: neither secret key nor value appears in serialized parts JSON or diagnostic.
	raw, err := json.Marshal(partsSecret)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), secretKey) || strings.Contains(string(raw), secretVal) {
		t.Fatalf("serialized FingerprintParts leaked secret: %s", string(raw))
	}

	// Addition and removal both report ONLY category 'other'.
	addMsg := DescribeFingerprintChange(partsBase, partsSecret, false)
	remMsg := DescribeFingerprintChange(partsSecret, partsBase, false)
	want := envChangedFullPolicyMsg + " (categories: other)"
	if addMsg != want || remMsg != want {
		t.Fatalf("unexpected category diff messages:\n add: %q\n rem: %q\nwant: %q", addMsg, remMsg, want)
	}
	if strings.Contains(addMsg, secretKey) || strings.Contains(addMsg, secretVal) {
		t.Fatalf("diagnostic leaked secret: %q", addMsg)
	}

	// Legacy parts without EnvCategoryHashes never emit false-positive category list.
	legacy := partsBase
	legacy.EnvCategoryHashes = nil
	legacyMsg := DescribeFingerprintChange(legacy, partsSecret, false)
	if legacyMsg != envChangedFullPolicyMsg {
		t.Fatalf("legacy comparison should omit categories: got %q, want %q", legacyMsg, envChangedFullPolicyMsg)
	}

	// Multiple changed categories appear sorted.
	multi := []string{"PATH=/bin", "TERM=dumb", "LANG=C.UTF-8", "CLAUDECODE=1"}
	_, partsMulti := GoFingerprintWithParts(cands, "go1.24", multi, nil, false)
	gotCats := changedEnvCategories(partsBase.EnvCategoryHashes, partsMulti.EnvCategoryHashes)
	wantCats := []string{EnvCatAgentHarness, EnvCatShellTerminal}
	if !reflect.DeepEqual(gotCats, wantCats) {
		t.Fatalf("changedEnvCategories = %v, want %v", gotCats, wantCats)
	}

	// Category hashes are order-independent.
	h1 := ComputeEnvCategoryHashes([]string{"PATH=/bin", "B=2", "A=1"})
	h2 := ComputeEnvCategoryHashes([]string{"A=1", "PATH=/bin", "B=2"})
	if !reflect.DeepEqual(h1, h2) {
		t.Fatalf("category hashes not deterministic across order: %v vs %v", h1, h2)
	}
}
