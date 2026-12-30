package config

import (
	"fmt"
	"math"
	"strings"
)

const (
	DefaultMaxAffectedRatio = 0.6
	DefaultMaxFullEntries   = 8
	MaxFullEntriesLimit     = 32
)

// ImpactTrigger maps matching changed paths to explicit non-import targets/packages or a full run.
type ImpactTrigger struct {
	Name      string
	Paths     []string
	Packages  []string
	Targets   []string
	All       bool
	Cacheable bool
}

// ImpactConfig is the optional [tests.impact] contract; zero value means auto-admission eligible.
type ImpactConfig struct {
	Configured       bool
	Enabled          bool
	EnabledSet       bool
	Mode             string
	Adapter          string
	MaxAffectedRatio float64
	AlwaysRun        []string
	Triggers         []ImpactTrigger
}

// IsDisabled reports whether impact selection is explicitly turned off.
func (c ImpactConfig) IsDisabled() bool {
	return c.Mode == "off" || (c.EnabledSet && !c.Enabled)
}

// IsReviewed reports whether impact selection was explicitly opted in (legacy enabled=true or mode="on").
func (c ImpactConfig) IsReviewed() bool {
	return c.Mode == "on" || c.Enabled
}

// IsAuto reports whether neither explicit opt-in nor explicit opt-out was configured.
func (c ImpactConfig) IsAuto() bool {
	return !c.IsDisabled() && !c.IsReviewed()
}

// CacheConfig is the optional [tests.cache] contract; omitted env_keys means full environment identity.
type CacheConfig struct {
	Configured     bool
	EnvKeys        []string
	EnvKeysSet     bool
	StrictEnv      bool
	MaxFullEntries int
}

var allowedImpactKeys = []string{"adapter", "always_run", "enabled", "max_affected_ratio", "mode", "triggers"}

var allowedImpactModes = []string{"auto", "on", "off"}

var allowedImpactAdapters = []string{"auto", "go", "vitest", "jest", "pytest"}

var allowedImpactTriggerKeys = []string{"all", "cacheable", "name", "packages", "paths", "targets"}

var allowedCacheKeys = []string{"env_keys", "max_full_entries", "strict_env"}

func decodeImpact(tests map[string]any) (ImpactConfig, error) {
	value, ok := tests["impact"]
	if !ok || value == nil {
		return ImpactConfig{}, nil
	}
	table, ok := value.(map[string]any)
	if !ok {
		return ImpactConfig{}, configError("tests.impact must be a table")
	}
	if unknown := unknownScopeKeys(table, allowedImpactKeys); len(unknown) > 0 {
		return ImpactConfig{}, unknownConfigError(
			"unknown key(s) in [tests.impact]: %s (allowed: %s)",
			strings.Join(unknown, ", "), strings.Join(allowedImpactKeys, ", "),
		)
	}
	enabled, enabledSet, err := asBool(table, "enabled", "tests.impact.enabled")
	if err != nil {
		return ImpactConfig{}, err
	}
	mode, err := decodeImpactMode(table)
	if err != nil {
		return ImpactConfig{}, err
	}
	if mode != "" && enabledSet {
		switch mode {
		case "on":
			if !enabled {
				return ImpactConfig{}, configError("tests.impact.enabled = false conflicts with tests.impact.mode = \"on\"")
			}
		case "off":
			if enabled {
				return ImpactConfig{}, configError("tests.impact.enabled = true conflicts with tests.impact.mode = \"off\"")
			}
		case "auto":
			return ImpactConfig{}, configError("tests.impact.enabled (%t) conflicts with tests.impact.mode = \"auto\"", enabled)
		}
	}
	if mode == "on" {
		enabled = true
	}
	adapter, err := decodeImpactAdapter(table)
	if err != nil {
		return ImpactConfig{}, err
	}
	ratio, ratioPresent, err := asRatio(table, "max_affected_ratio", "tests.impact.max_affected_ratio")
	if err != nil {
		return ImpactConfig{}, err
	}
	if !ratioPresent {
		ratio = DefaultMaxAffectedRatio
	}
	alwaysRun, _, err := asNonEmptyStrings(table, "always_run", "tests.impact.always_run")
	if err != nil {
		return ImpactConfig{}, err
	}
	triggers, err := decodeImpactTriggers(table)
	if err != nil {
		return ImpactConfig{}, err
	}
	return ImpactConfig{
		Configured:       true,
		Enabled:          enabled,
		EnabledSet:       enabledSet,
		Mode:             mode,
		Adapter:          adapter,
		MaxAffectedRatio: ratio,
		AlwaysRun:        alwaysRun,
		Triggers:         triggers,
	}, nil
}

func decodeImpactMode(table map[string]any) (string, error) {
	value, ok := table["mode"]
	if !ok || value == nil {
		return "", nil
	}
	mode, ok := value.(string)
	if !ok {
		return "", configError("tests.impact.mode must be a string")
	}
	for _, allowed := range allowedImpactModes {
		if mode == allowed {
			return mode, nil
		}
	}
	return "", configError("tests.impact.mode must be one of %s (got %q)", strings.Join(allowedImpactModes, ", "), mode)
}

func decodeImpactAdapter(table map[string]any) (string, error) {
	value, ok := table["adapter"]
	if !ok || value == nil {
		return "", nil
	}
	adapter, ok := value.(string)
	if !ok {
		return "", configError("tests.impact.adapter must be a string")
	}
	for _, allowed := range allowedImpactAdapters {
		if adapter == allowed {
			return adapter, nil
		}
	}
	return "", configError("tests.impact.adapter must be one of %s (got %q)", strings.Join(allowedImpactAdapters, ", "), adapter)
}

func decodeImpactTriggers(table map[string]any) ([]ImpactTrigger, error) {
	value, ok := table["triggers"]
	if !ok || value == nil {
		return nil, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, configError("tests.impact.triggers must be an array of tables")
	}
	triggers := make([]ImpactTrigger, 0, len(items))
	seen := make(map[string]bool, len(items))
	for index, item := range items {
		prefix := fmt.Sprintf("tests.impact.triggers[%d]", index)
		raw, ok := item.(map[string]any)
		if !ok {
			return nil, configError("%s must be a table", prefix)
		}
		if unknown := unknownScopeKeys(raw, allowedImpactTriggerKeys); len(unknown) > 0 {
			return nil, unknownConfigError(
				"unknown key(s) in %s: %s (allowed: %s)",
				prefix, strings.Join(unknown, ", "), strings.Join(allowedImpactTriggerKeys, ", "),
			)
		}
		name, ok := raw["name"].(string)
		if !ok || strings.TrimSpace(name) == "" {
			return nil, configError("%s.name must be a non-empty string", prefix)
		}
		if !validScopeName(name) {
			return nil, configError("%s.name must use only letters, digits, '.', '_' or '-'", prefix)
		}
		if seen[name] {
			return nil, configError("duplicate trigger name in tests.impact.triggers: %s", name)
		}
		seen[name] = true
		paths, present, err := asStringList(raw, "paths", prefix+".paths")
		if err != nil {
			return nil, err
		}
		if !present || len(paths) == 0 {
			return nil, configError("%s.paths must contain at least one pattern", prefix)
		}
		for pathIndex, pattern := range paths {
			if err := validatePathPattern(pattern, fmt.Sprintf("%s.paths[%d]", prefix, pathIndex)); err != nil {
				return nil, err
			}
		}
		all, _, err := asBool(raw, "all", prefix+".all")
		if err != nil {
			return nil, err
		}
		packages, packagesPresent, err := asNonEmptyStrings(raw, "packages", prefix+".packages")
		if err != nil {
			return nil, err
		}
		targets, targetsPresent, err := asNonEmptyStrings(raw, "targets", prefix+".targets")
		if err != nil {
			return nil, err
		}
		if packagesPresent && targetsPresent {
			return nil, configError("%s cannot set both packages and targets", prefix)
		}
		if !all && len(packages) == 0 && len(targets) == 0 {
			return nil, configError("%s must set all = true or non-empty packages or targets", prefix)
		}
		cacheable, _, err := asBool(raw, "cacheable", prefix+".cacheable")
		if err != nil {
			return nil, err
		}
		triggers = append(triggers, ImpactTrigger{
			Name: name, Paths: paths, Packages: packages, Targets: targets, All: all, Cacheable: cacheable,
		})
	}
	return triggers, nil
}

func decodeCache(tests map[string]any) (CacheConfig, error) {
	value, ok := tests["cache"]
	if !ok || value == nil {
		return CacheConfig{}, nil
	}
	table, ok := value.(map[string]any)
	if !ok {
		return CacheConfig{}, configError("tests.cache must be a table")
	}
	if unknown := unknownScopeKeys(table, allowedCacheKeys); len(unknown) > 0 {
		return CacheConfig{}, unknownConfigError(
			"unknown key(s) in [tests.cache]: %s (allowed: %s)",
			strings.Join(unknown, ", "), strings.Join(allowedCacheKeys, ", "),
		)
	}
	envKeys, envKeysSet, err := asStringList(table, "env_keys", "tests.cache.env_keys")
	if err != nil {
		return CacheConfig{}, err
	}
	for index, key := range envKeys {
		if !validEnvKeyName(key) {
			return CacheConfig{}, configError("tests.cache.env_keys[%d] must be a valid environment variable name", index)
		}
	}
	strictEnv, _, err := asBool(table, "strict_env", "tests.cache.strict_env")
	if err != nil {
		return CacheConfig{}, err
	}
	maxEntries, present, err := asBoundedInt(table, "max_full_entries", "tests.cache.max_full_entries", 1, MaxFullEntriesLimit)
	if err != nil {
		return CacheConfig{}, err
	}
	if !present {
		maxEntries = DefaultMaxFullEntries
	}
	return CacheConfig{
		Configured:     true,
		EnvKeys:        envKeys,
		EnvKeysSet:     envKeysSet,
		StrictEnv:      strictEnv,
		MaxFullEntries: maxEntries,
	}, nil
}

func asRatio(table map[string]any, key, fullKey string) (float64, bool, error) {
	value, ok := table[key]
	if !ok || value == nil {
		return 0, false, nil
	}
	var ratio float64
	switch number := value.(type) {
	case float64:
		ratio = number
	case int64:
		ratio = float64(number)
	default:
		return 0, true, configError("%s must be a number", fullKey)
	}
	if math.IsNaN(ratio) || math.IsInf(ratio, 0) || ratio <= 0 || ratio > 1 {
		return 0, true, configError("%s must be in (0, 1]", fullKey)
	}
	return ratio, true, nil
}

func asBoundedInt(table map[string]any, key, fullKey string, minVal, maxVal int) (int, bool, error) {
	value, ok := table[key]
	if !ok || value == nil {
		return 0, false, nil
	}
	number, ok := value.(int64)
	if !ok {
		return 0, true, configError("%s must be an integer", fullKey)
	}
	if number < int64(minVal) || number > int64(maxVal) {
		return 0, true, configError("%s must be between %d and %d", fullKey, minVal, maxVal)
	}
	return int(number), true, nil
}

func asNonEmptyStrings(table map[string]any, key, fullKey string) ([]string, bool, error) {
	items, present, err := asStringList(table, key, fullKey)
	if err != nil || !present {
		return nil, present, err
	}
	for index, item := range items {
		if strings.TrimSpace(item) == "" || hasControlChar(item) {
			return nil, true, configError("%s[%d] must be a non-empty string", fullKey, index)
		}
	}
	return items, true, nil
}

func validEnvKeyName(name string) bool {
	if strings.TrimSpace(name) == "" || strings.Contains(name, "=") || hasControlChar(name) {
		return false
	}
	return true
}

func hasControlChar(value string) bool {
	for _, char := range value {
		if char < 0x20 || char == 0x7f {
			return true
		}
	}
	return false
}
