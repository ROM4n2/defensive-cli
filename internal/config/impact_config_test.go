package config

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLoadDecodesImpactAndCacheWithDefaults(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/x\n")
	writeFile(t, filepath.Join(root, ".dfs.toml"), `
[tests]
command = ["go", "test", "./..."]

[tests.impact]
enabled = true
always_run = ["./tests/e2e"]

[[tests.impact.triggers]]
name = "e2e-cli"
paths = ["cmd/**", "internal/cli/**"]
packages = ["./tests/e2e"]

[[tests.impact.triggers]]
name = "schema-all"
paths = ["schema/**"]
all = true
cacheable = true

[tests.cache]
env_keys = ["MY_FLAG"]
`)
	cfg, err := Load(root)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	wantImpact := ImpactConfig{
		Configured:       true,
		Enabled:          true,
		EnabledSet:       true,
		MaxAffectedRatio: 0.6,
		AlwaysRun:        []string{"./tests/e2e"},
		Triggers: []ImpactTrigger{
			{Name: "e2e-cli", Paths: []string{"cmd/**", "internal/cli/**"}, Packages: []string{"./tests/e2e"}, Cacheable: false},
			{Name: "schema-all", Paths: []string{"schema/**"}, All: true, Cacheable: true},
		},
	}
	if !reflect.DeepEqual(cfg.Impact, wantImpact) {
		t.Fatalf("impact = %+v, want %+v", cfg.Impact, wantImpact)
	}
	wantCache := CacheConfig{
		Configured:     true,
		EnvKeys:        []string{"MY_FLAG"},
		EnvKeysSet:     true,
		MaxFullEntries: 8,
	}
	if !reflect.DeepEqual(cfg.Cache, wantCache) {
		t.Fatalf("cache = %+v, want %+v", cfg.Cache, wantCache)
	}
}

func TestLoadImpactAndCacheUnconfiguredAndExplicitEdges(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/x\n")
	cfg, err := Load(root)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !reflect.DeepEqual(cfg.Impact, ImpactConfig{}) || !reflect.DeepEqual(cfg.Cache, CacheConfig{}) {
		t.Fatalf("unconfigured impact/cache must be zero: impact=%+v cache=%+v", cfg.Impact, cfg.Cache)
	}

	writeFile(t, filepath.Join(root, ".dfs.toml"), `
[tests.impact]
max_affected_ratio = 1

[tests.cache]
env_keys = []
max_full_entries = 32
`)
	cfg, err = Load(root)
	if err != nil {
		t.Fatalf("load explicit edges: %v", err)
	}
	if !cfg.Impact.Configured || cfg.Impact.Enabled || cfg.Impact.MaxAffectedRatio != 1 {
		t.Fatalf("impact = %+v", cfg.Impact)
	}
	if !cfg.Cache.Configured || !cfg.Cache.EnvKeysSet || len(cfg.Cache.EnvKeys) != 0 || cfg.Cache.MaxFullEntries != 32 {
		t.Fatalf("cache = %+v", cfg.Cache)
	}

	writeFile(t, filepath.Join(root, ".dfs.toml"), `
[tests.cache]
max_full_entries = 4
`)
	cfg, err = Load(root)
	if err != nil {
		t.Fatalf("load cache without env_keys: %v", err)
	}
	if cfg.Cache.EnvKeysSet || cfg.Cache.MaxFullEntries != 4 || cfg.Cache.StrictEnv {
		t.Fatalf("cache = %+v", cfg.Cache)
	}

	writeFile(t, filepath.Join(root, ".dfs.toml"), `
[tests.cache]
strict_env = true
`)
	cfg, err = Load(root)
	if err != nil {
		t.Fatalf("load cache with strict_env: %v", err)
	}
	if !cfg.Cache.Configured || !cfg.Cache.StrictEnv || cfg.Cache.EnvKeysSet || cfg.Cache.MaxFullEntries != 8 {
		t.Fatalf("cache = %+v", cfg.Cache)
	}

	writeFile(t, filepath.Join(root, ".dfs.toml"), `
[tests.cache]
strict_env = true
env_keys = ["MY_FLAG"]
`)
	cfg, err = Load(root)
	if err != nil {
		t.Fatalf("load cache with strict_env + env_keys: %v", err)
	}
	if !cfg.Cache.StrictEnv || !cfg.Cache.EnvKeysSet || !reflect.DeepEqual(cfg.Cache.EnvKeys, []string{"MY_FLAG"}) {
		t.Fatalf("cache = %+v", cfg.Cache)
	}
}

func TestLoadRejectsInvalidImpactAndCache(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		needle string
	}{
		{
			name:   "non-table-impact",
			body:   "[tests]\nimpact = true\n",
			needle: "tests.impact must be a table",
		},
		{
			name:   "unknown-impact-key",
			body:   "[tests.impact]\nbogus = \"fast\"\n",
			needle: "unknown key(s) in [tests.impact]: bogus",
		},
		{
			name:   "invalid-impact-mode",
			body:   "[tests.impact]\nmode = \"fast\"\n",
			needle: "tests.impact.mode must be one of auto, on, off",
		},
		{
			name:   "empty-impact-mode",
			body:   "[tests.impact]\nmode = \"\"\n",
			needle: "tests.impact.mode must be one of auto, on, off",
		},
		{
			name:   "impact-mode-type",
			body:   "[tests.impact]\nmode = 123\n",
			needle: "tests.impact.mode must be a string",
		},
		{
			name:   "impact-conflict-false-on",
			body:   "[tests.impact]\nenabled = false\nmode = \"on\"\n",
			needle: "conflicts with",
		},
		{
			name:   "impact-conflict-true-off",
			body:   "[tests.impact]\nenabled = true\nmode = \"off\"\n",
			needle: "conflicts with",
		},
		{
			name:   "impact-conflict-true-auto",
			body:   "[tests.impact]\nenabled = true\nmode = \"auto\"\n",
			needle: "conflicts with",
		},
		{
			name:   "impact-conflict-false-auto",
			body:   "[tests.impact]\nenabled = false\nmode = \"auto\"\n",
			needle: "conflicts with",
		},
		{
			name:   "impact-ratio-zero",
			body:   "[tests.impact]\nmax_affected_ratio = 0\n",
			needle: "tests.impact.max_affected_ratio must be in (0, 1]",
		},
		{
			name:   "impact-ratio-negative",
			body:   "[tests.impact]\nmax_affected_ratio = -0.2\n",
			needle: "tests.impact.max_affected_ratio must be in (0, 1]",
		},
		{
			name:   "impact-ratio-above-one",
			body:   "[tests.impact]\nmax_affected_ratio = 1.1\n",
			needle: "tests.impact.max_affected_ratio must be in (0, 1]",
		},
		{
			name:   "impact-ratio-nan",
			body:   "[tests.impact]\nmax_affected_ratio = nan\n",
			needle: "tests.impact.max_affected_ratio must be in (0, 1]",
		},
		{
			name:   "impact-ratio-type",
			body:   "[tests.impact]\nmax_affected_ratio = \"0.6\"\n",
			needle: "tests.impact.max_affected_ratio must be a number",
		},
		{
			name:   "always-run-blank",
			body:   "[tests.impact]\nalways_run = [\"  \"]\n",
			needle: "tests.impact.always_run[0] must be a non-empty string",
		},
		{
			name:   "triggers-not-array",
			body:   "[tests.impact]\ntriggers = \"e2e\"\n",
			needle: "tests.impact.triggers must be an array of tables",
		},
		{
			name:   "trigger-unknown-key",
			body:   "[[tests.impact.triggers]]\nname = \"e2e\"\npaths = [\"cmd/**\"]\nall = true\nextra = 1\n",
			needle: "unknown key(s) in tests.impact.triggers[0]: extra",
		},
		{
			name:   "trigger-invalid-name",
			body:   "[[tests.impact.triggers]]\nname = \"bad name\"\npaths = [\"cmd/**\"]\nall = true\n",
			needle: "tests.impact.triggers[0].name must use only letters, digits, '.', '_' or '-'",
		},
		{
			name:   "trigger-duplicate-name",
			body:   "[[tests.impact.triggers]]\nname = \"e2e\"\npaths = [\"cmd/**\"]\nall = true\n[[tests.impact.triggers]]\nname = \"e2e\"\npaths = [\"web/**\"]\nall = true\n",
			needle: "duplicate trigger name in tests.impact.triggers: e2e",
		},
		{
			name:   "trigger-parent-glob",
			body:   "[[tests.impact.triggers]]\nname = \"e2e\"\npaths = [\"../cmd/**\"]\nall = true\n",
			needle: "tests.impact.triggers[0].paths[0] must stay inside the repository root",
		},
		{
			name:   "trigger-backslash-glob",
			body:   "[[tests.impact.triggers]]\nname = \"e2e\"\npaths = [\"cmd\\\\**\"]\nall = true\n",
			needle: "tests.impact.triggers[0].paths[0] must use forward slashes",
		},
		{
			name:   "trigger-abs-glob",
			body:   "[[tests.impact.triggers]]\nname = \"e2e\"\npaths = [\"/cmd/**\"]\nall = true\n",
			needle: "tests.impact.triggers[0].paths[0] must be a relative path glob",
		},
		{
			name:   "trigger-missing-target",
			body:   "[[tests.impact.triggers]]\nname = \"e2e\"\npaths = [\"cmd/**\"]\n",
			needle: "tests.impact.triggers[0] must set all = true or non-empty packages",
		},
		{
			name:   "trigger-empty-packages",
			body:   "[[tests.impact.triggers]]\nname = \"e2e\"\npaths = [\"cmd/**\"]\npackages = []\nall = false\n",
			needle: "tests.impact.triggers[0] must set all = true or non-empty packages",
		},
		{
			name:   "trigger-cacheable-type",
			body:   "[[tests.impact.triggers]]\nname = \"e2e\"\npaths = [\"cmd/**\"]\nall = true\ncacheable = \"no\"\n",
			needle: "tests.impact.triggers[0].cacheable must be a boolean",
		},
		{
			name:   "impact-adapter-unknown",
			body:   "[tests.impact]\nadapter = \"mocha\"\n",
			needle: "tests.impact.adapter must be one of",
		},
		{
			name:   "impact-adapter-empty",
			body:   "[tests.impact]\nadapter = \"\"\n",
			needle: "tests.impact.adapter must be one of",
		},
		{
			name:   "impact-adapter-type",
			body:   "[tests.impact]\nadapter = 42\n",
			needle: "tests.impact.adapter must be a string",
		},
		{
			name:   "trigger-packages-and-targets-both",
			body:   "[[tests.impact.triggers]]\nname = \"e2e\"\npaths = [\"src/**\"]\npackages = [\"./a\"]\ntargets = [\"tests/a.test.ts\"]\n",
			needle: "cannot set both packages and targets",
		},
		{
			name:   "trigger-empty-targets",
			body:   "[[tests.impact.triggers]]\nname = \"e2e\"\npaths = [\"src/**\"]\ntargets = []\nall = false\n",
			needle: "tests.impact.triggers[0] must set all = true or non-empty packages",
		},
		{
			name:   "trigger-blank-target-item",
			body:   "[[tests.impact.triggers]]\nname = \"e2e\"\npaths = [\"src/**\"]\ntargets = [\"  \"]\n",
			needle: "tests.impact.triggers[0].targets[0] must be a non-empty string",
		},
		{
			name:   "non-table-cache",
			body:   "[tests]\ncache = true\n",
			needle: "tests.cache must be a table",
		},
		{
			name:   "unknown-cache-key",
			body:   "[tests.cache]\nttl = 10\n",
			needle: "unknown key(s) in [tests.cache]: ttl",
		},
		{
			name:   "cache-max-entries-zero",
			body:   "[tests.cache]\nmax_full_entries = 0\n",
			needle: "tests.cache.max_full_entries must be between 1 and 32",
		},
		{
			name:   "cache-max-entries-above-limit",
			body:   "[tests.cache]\nmax_full_entries = 33\n",
			needle: "tests.cache.max_full_entries must be between 1 and 32",
		},
		{
			name:   "cache-max-entries-type",
			body:   "[tests.cache]\nmax_full_entries = 8.5\n",
			needle: "tests.cache.max_full_entries must be an integer",
		},
		{
			name:   "cache-env-key-equals",
			body:   "[tests.cache]\nenv_keys = [\"FOO=bar\"]\n",
			needle: "tests.cache.env_keys[0] must be a valid environment variable name",
		},
		{
			name:   "cache-env-key-blank",
			body:   "[tests.cache]\nenv_keys = [\"\"]\n",
			needle: "tests.cache.env_keys[0] must be a valid environment variable name",
		},
		{
			name:   "cache-strict-env-type",
			body:   "[tests.cache]\nstrict_env = \"yes\"\n",
			needle: "tests.cache.strict_env must be a boolean",
		},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, filepath.Join(root, ".dfs.toml"), item.body)
			_, err := Load(root)
			if err == nil {
				t.Fatalf("expected error")
			}
			var cfgErr *ConfigError
			if !errors.As(err, &cfgErr) {
				t.Fatalf("expected ConfigError, got %T: %v", err, err)
			}
			if !strings.Contains(err.Error(), item.needle) {
				t.Fatalf("error %q lacks %q", err.Error(), item.needle)
			}
		})
	}
}

func TestLoadImpactAdapterAndTargets(t *testing.T) {
	for _, adapter := range []string{"auto", "go", "vitest", "jest", "pytest"} {
		t.Run("adapter-"+adapter, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, filepath.Join(root, ".dfs.toml"), `
[tests.impact]
enabled = true
adapter = "`+adapter+`"

[[tests.impact.triggers]]
name = "shared-target"
paths = ["schema/**"]
targets = ["tests/schema.test.ts"]
`)
			cfg, err := Load(root)
			if err != nil {
				t.Fatalf("load: %v", err)
			}
			if cfg.Impact.Adapter != adapter {
				t.Fatalf("adapter = %q, want %q", cfg.Impact.Adapter, adapter)
			}
			wantTargets := []string{"tests/schema.test.ts"}
			if len(cfg.Impact.Triggers) != 1 || !reflect.DeepEqual(cfg.Impact.Triggers[0].Targets, wantTargets) || len(cfg.Impact.Triggers[0].Packages) != 0 {
				t.Fatalf("triggers = %+v", cfg.Impact.Triggers)
			}
		})
	}
}

func TestLoadImpactModesAndForeignMarkers(t *testing.T) {
	cases := []struct {
		name         string
		body         string
		wantAuto     bool
		wantReviewed bool
		wantDisabled bool
	}{
		{"omitted-both", "[tests.impact]\nmax_affected_ratio = 0.5\n", true, false, false},
		{"explicit-auto", "[tests.impact]\nmode = \"auto\"\n", true, false, false},
		{"explicit-on", "[tests.impact]\nmode = \"on\"\n", false, true, false},
		{"explicit-off", "[tests.impact]\nmode = \"off\"\n", false, false, true},
		{"legacy-enabled-true", "[tests.impact]\nenabled = true\n", false, true, false},
		{"legacy-enabled-false", "[tests.impact]\nenabled = false\n", false, false, true},
		{"agreeing-true-on", "[tests.impact]\nenabled = true\nmode = \"on\"\n", false, true, false},
		{"agreeing-false-off", "[tests.impact]\nenabled = false\nmode = \"off\"\n", false, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, filepath.Join(root, "go.mod"), "module example.com/m\n")
			writeFile(t, filepath.Join(root, ".dfs.toml"), tc.body)
			cfg, err := Load(root)
			if err != nil {
				t.Fatalf("load: %v", err)
			}
			if cfg.Impact.IsAuto() != tc.wantAuto || cfg.Impact.IsReviewed() != tc.wantReviewed || cfg.Impact.IsDisabled() != tc.wantDisabled {
				t.Fatalf("impact=%+v auto=%v reviewed=%v disabled=%v, want %v/%v/%v",
					cfg.Impact, cfg.Impact.IsAuto(), cfg.Impact.IsReviewed(), cfg.Impact.IsDisabled(),
					tc.wantAuto, tc.wantReviewed, tc.wantDisabled)
			}
		})
	}

	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/mixed\n")
	writeFile(t, filepath.Join(root, "Cargo.toml"), "[package]\nname = \"x\"\n")
	writeFile(t, filepath.Join(root, "build.gradle.kts"), "")
	writeFile(t, filepath.Join(root, "app.sln"), "")
	writeFile(t, filepath.Join(root, "lib.csproj"), "")
	facts, err := InspectRoot(root)
	if err != nil {
		t.Fatalf("InspectRoot: %v", err)
	}
	want := []string{"Cargo.toml", "app.sln", "build.gradle.kts", "lib.csproj"}
	if !reflect.DeepEqual(facts.ForeignMarkers, want) {
		t.Fatalf("ForeignMarkers = %v, want %v", facts.ForeignMarkers, want)
	}
}
