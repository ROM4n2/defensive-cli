// Package config owns configuration defaults, .dfs.toml decoding/validation and
// test-command detection. It is infrastructure: no upper-layer imports.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

const (
	MaxFiles            = 30
	MaxChangedLines     = 900
	MaxStopFailures     = 3
	MapMaxStaleCommits  = 20
	CoverageGapLabel    = "Go migration coverage gaps"
	ConfigFileName      = ".dfs.toml"
	DefaultConfigSource = "defaults"
	LoadedConfigSource  = ".dfs.toml"
)

var ProtectedPaths = []string{
	".github/workflows/**",
	".dfs.toml",
	".githooks/**",
	".git/hooks/**",
}

var SkipMarkers = []string{
	"pytest.mark.skip",
	"pytest.mark.skipif",
	"@unittest.skip",
	"unittest.skip(",
	"t.Skip(",
	"t.SkipNow(",
	"it.skip(",
	"describe.skip(",
	"@Disabled",
}

var rootMarkerNames = []string{
	"go.mod",
	"go.work",
	"package.json",
	"pyproject.toml",
	"setup.py",
	"setup.cfg",
	"pytest.ini",
	"tox.ini",
}

var allowedSectionKeys = map[string][]string{
	"tests": {
		"command",
		"fast_command",
		"acceptance_command",
		"resume",
		"run_timeout_s",
		"reuse_full",
		"scopes",
		"impact",
		"cache",
		"go_modules",
	},
	"gate": {
		"protected_paths",
		"skip_markers",
		"max_files",
		"max_changed_lines",
		"max_stop_failures",
		"map_max_stale_commits",
		"hygiene",
	},
	"leak": {
		"extra_patterns",
	},
}

var sectionOrder = []string{"tests", "gate", "leak"}

// CoverageGaps is the single list of migration gaps surfaced by unsupported-input blocks.
var CoverageGaps []string

type UnsupportedError struct {
	Input string
}

func (e *UnsupportedError) Error() string {
	return fmt.Sprintf("unsupported input %s (not covered in %s: %s)", e.Input, CoverageGapLabel, GapSummary())
}

// ConfigError is a malformed or unknown .dfs.toml; it always blocks, never silently skips.
type ConfigError struct {
	Message    string
	UnknownKey bool
}

func (e *ConfigError) Error() string {
	return e.Message
}

func configError(format string, args ...any) error {
	return &ConfigError{Message: fmt.Sprintf(format, args...)}
}

func unknownConfigError(format string, args ...any) error {
	return &ConfigError{Message: fmt.Sprintf(format, args...), UnknownKey: true}
}

func GapSummary() string {
	return strings.Join(CoverageGaps, ", ")
}

func UnsupportedCommand(subject string) string {
	return fmt.Sprintf("unsupported command %s (not covered in %s: %s)", subject, CoverageGapLabel, GapSummary())
}

const CoverageGapAction = "use dfs-cli v4.5.0 until the listed coverage gaps are implemented."

type Config struct {
	Root                string
	TestCommand         []string
	FastCommand         []string
	AcceptanceCommand   []string
	TestCommandExplicit bool
	ProtectedPaths      []string
	SkipMarkers         []string
	MaxFiles            int
	MaxChangedLines     int
	MaxStopFailures     int
	MapMaxStaleCommits  int
	LeakExtraPatterns   []string
	GateHygiene         GateHygieneConfig
	Source              string
	Resume              bool
	RunTimeoutS         int
	ReuseFull           bool
	Scopes              ScopeConfig
	Impact              ImpactConfig
	Cache               CacheConfig
	GoModules           []GoModuleRule
}

func Defaults(root string, command []string) Config {
	return Config{
		Root:               root,
		TestCommand:        append([]string(nil), command...),
		ProtectedPaths:     append([]string(nil), ProtectedPaths...),
		SkipMarkers:        append([]string(nil), SkipMarkers...),
		MaxFiles:           MaxFiles,
		MaxChangedLines:    MaxChangedLines,
		MaxStopFailures:    MaxStopFailures,
		MapMaxStaleCommits: MapMaxStaleCommits,
		Source:             DefaultConfigSource,
	}
}

// Load layers .dfs.toml over engine-detected defaults; a malformed file fails closed.
func Load(root string) (Config, error) {
	detected := DetectTestCommand(root)
	path := filepath.Join(root, ConfigFileName)
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return Defaults(root, detected), nil
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return Config{}, configError("%s is not valid TOML: %v", ConfigFileName, err)
	}
	var raw map[string]any
	if err := toml.Unmarshal(body, &raw); err != nil {
		return Config{}, configError("%s is not valid TOML: %v", ConfigFileName, err)
	}
	if err := validateSchema(raw); err != nil {
		return Config{}, err
	}
	tests := section(raw, "tests")
	gate := section(raw, "gate")
	leak := section(raw, "leak")

	explicitCommand, _, err := asStringList(tests, "command", "tests.command")
	if err != nil {
		return Config{}, err
	}
	command := explicitCommand
	if len(command) == 0 {
		command = detected
	}
	if len(command) == 0 {
		return Config{}, configError("tests.command must contain at least one element")
	}
	fast, _, err := asStringList(tests, "fast_command", "tests.fast_command")
	if err != nil {
		return Config{}, err
	}
	acceptance, acceptancePresent, err := asStringList(tests, "acceptance_command", "tests.acceptance_command")
	if err != nil {
		return Config{}, err
	}
	if acceptancePresent {
		if len(acceptance) == 0 || strings.TrimSpace(acceptance[0]) == "" {
			return Config{}, configError("tests.acceptance_command must contain an executable")
		}
	}
	resume, _, err := asBool(tests, "resume", "tests.resume")
	if err != nil {
		return Config{}, err
	}
	runTimeout, timeoutPresent, err := asInt(tests, "run_timeout_s", "tests.run_timeout_s", 0)
	if err != nil {
		return Config{}, err
	}
	if !timeoutPresent {
		runTimeout = 0
	}
	reuseFull, _, err := asBool(tests, "reuse_full", "tests.reuse_full")
	if err != nil {
		return Config{}, err
	}
	scopes, err := decodeScopes(tests)
	if err != nil {
		return Config{}, err
	}
	impact, err := decodeImpact(tests)
	if err != nil {
		return Config{}, err
	}
	cache, err := decodeCache(tests)
	if err != nil {
		return Config{}, err
	}
	goModules, err := decodeGoModules(tests)
	if err != nil {
		return Config{}, err
	}

	protected, protectedPresent, err := asStringList(gate, "protected_paths", "gate.protected_paths")
	if err != nil {
		return Config{}, err
	}
	if !protectedPresent {
		protected = append([]string(nil), ProtectedPaths...)
	}
	markers, markersPresent, err := asStringList(gate, "skip_markers", "gate.skip_markers")
	if err != nil {
		return Config{}, err
	}
	if !markersPresent {
		markers = append([]string(nil), SkipMarkers...)
	}
	maxFiles, err := intWithDefault(gate, "max_files", "gate.max_files", 1, MaxFiles)
	if err != nil {
		return Config{}, err
	}
	maxLines, err := intWithDefault(gate, "max_changed_lines", "gate.max_changed_lines", 1, MaxChangedLines)
	if err != nil {
		return Config{}, err
	}
	maxFailures, err := intWithDefault(gate, "max_stop_failures", "gate.max_stop_failures", 1, MaxStopFailures)
	if err != nil {
		return Config{}, err
	}
	staleCommits, err := intWithDefault(gate, "map_max_stale_commits", "gate.map_max_stale_commits", 0, MapMaxStaleCommits)
	if err != nil {
		return Config{}, err
	}
	gateHygiene, err := decodeGateHygiene(gate)
	if err != nil {
		return Config{}, err
	}
	extra, _, err := asStringList(leak, "extra_patterns", "leak.extra_patterns")
	if err != nil {
		return Config{}, err
	}

	cfg := Config{
		Root:                root,
		TestCommand:         append([]string(nil), command...),
		AcceptanceCommand:   acceptance,
		TestCommandExplicit: len(explicitCommand) > 0,
		ProtectedPaths:      append([]string(nil), protected...),
		SkipMarkers:         append([]string(nil), markers...),
		MaxFiles:            maxFiles,
		MaxChangedLines:     maxLines,
		MaxStopFailures:     maxFailures,
		MapMaxStaleCommits:  staleCommits,
		LeakExtraPatterns:   extra,
		GateHygiene:         gateHygiene,
		Source:              LoadedConfigSource,
		Resume:              resume,
		RunTimeoutS:         runTimeout,
		ReuseFull:           reuseFull,
		Scopes:              scopes,
		Impact:              impact,
		Cache:               cache,
		GoModules:           goModules,
	}
	if len(fast) > 0 {
		cfg.FastCommand = append([]string(nil), fast...)
	}
	if acceptancePresent {
		cfg.AcceptanceCommand = append([]string(nil), acceptance...)
	}
	return cfg, nil
}

func validateSchema(raw map[string]any) error {
	unknown := make([]string, 0)
	for name := range raw {
		if _, ok := allowedSectionKeys[name]; !ok {
			unknown = append(unknown, name)
		}
	}
	sort.Strings(unknown)
	if len(unknown) > 0 {
		for _, name := range unknown {
			if name == "run" {
				return unknownConfigError("unknown section [run] in .dfs.toml (did you mean [tests]?)")
			}
		}
		allowed := make([]string, 0, len(allowedSectionKeys))
		for name := range allowedSectionKeys {
			allowed = append(allowed, name)
		}
		sort.Strings(allowed)
		return unknownConfigError(
			"unknown section(s) in .dfs.toml: %s (allowed: %s)", strings.Join(unknown, ", "), strings.Join(allowed, ", "),
		)
	}
	for _, name := range sectionOrder {
		value, ok := raw[name]
		if !ok || value == nil {
			continue
		}
		table, ok := value.(map[string]any)
		if !ok {
			return configError("[%s] must be a table", name)
		}
		allowedKeys := append([]string(nil), allowedSectionKeys[name]...)
		sort.Strings(allowedKeys)
		allowedSet := make(map[string]bool, len(allowedKeys))
		for _, key := range allowedKeys {
			allowedSet[key] = true
		}
		unknownKeys := make([]string, 0)
		for key := range table {
			if !allowedSet[key] {
				unknownKeys = append(unknownKeys, key)
			}
		}
		sort.Strings(unknownKeys)
		if len(unknownKeys) > 0 {
			return unknownConfigError(
				"unknown key(s) in [%s]: %s (allowed: %s)",
				name, strings.Join(unknownKeys, ", "), strings.Join(allowedKeys, ", "),
			)
		}
	}
	return nil
}

func section(raw map[string]any, name string) map[string]any {
	value, ok := raw[name]
	if !ok {
		return nil
	}
	table, _ := value.(map[string]any)
	return table
}

func asStringList(table map[string]any, key, fullKey string) ([]string, bool, error) {
	value, ok := table[key]
	if !ok || value == nil {
		return nil, false, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, true, configError("%s must be an array of strings", fullKey)
	}
	result := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := item.(string)
		if !ok {
			return nil, true, configError("%s must be an array of strings", fullKey)
		}
		result = append(result, text)
	}
	return result, true, nil
}

func asInt(table map[string]any, key, fullKey string, minimum int) (int, bool, error) {
	value, ok := table[key]
	if !ok || value == nil {
		return 0, false, nil
	}
	number, ok := value.(int64)
	if !ok {
		return 0, true, configError("%s must be an integer", fullKey)
	}
	if number < int64(minimum) {
		return 0, true, configError("%s must be >= %d", fullKey, minimum)
	}
	return int(number), true, nil
}

func intWithDefault(table map[string]any, key, fullKey string, minimum, fallback int) (int, error) {
	value, present, err := asInt(table, key, fullKey, minimum)
	if err != nil {
		return 0, err
	}
	if !present {
		return fallback, nil
	}
	return value, nil
}

func asBool(table map[string]any, key, fullKey string) (bool, bool, error) {
	value, ok := table[key]
	if !ok || value == nil {
		return false, false, nil
	}
	flag, ok := value.(bool)
	if !ok {
		return false, true, configError("%s must be a boolean", fullKey)
	}
	return flag, true, nil
}

func DetectTestCommand(root string) []string {
	if isRegularFile(filepath.Join(root, "go.mod")) || HasValidGoWork(root) {
		return []string{"go", "test", "./..."}
	}
	if isRegularFile(filepath.Join(root, "package.json")) {
		return []string{"npm", "test", "--silent"}
	}
	return DetectPytestCommand(root)
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// HasRootMarker matches the old subprojects root marker set: manifests or a root tests dir.
func HasRootMarker(root string) bool {
	for _, name := range rootMarkerNames {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			return true
		}
	}
	for _, name := range []string{"tests", "test"} {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			return true
		}
	}
	return false
}

var pytestLocalExecutables = []string{".venv/Scripts/pytest.exe", ".venv/bin/pytest"}

func DetectPytestCommand(root string) []string {
	for _, rel := range pytestLocalExecutables {
		candidate := filepath.Join(root, filepath.FromSlash(rel))
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return []string{filepath.ToSlash(candidate), "-q"}
		}
	}
	return []string{"pytest", "-q"}
}
