package config

import (
	"fmt"
	"sort"
	"strings"
)

// ScopeRule maps changed paths to one named test suite command.
type ScopeRule struct {
	Name         string
	Paths        []string
	Command      []string
	AllowNoTests bool
}

// ScopeConfig is the optional [tests.scopes] contract; zero value means inactive.
type ScopeConfig struct {
	Configured   bool
	AllowNoTests bool
	NoTestPaths  []string
	SharedPaths  []string
	Rules        []ScopeRule
}

var allowedScopeKeys = []string{"allow_no_tests", "no_test_paths", "rules", "shared_paths"}

var allowedScopeRuleKeys = []string{"allow_no_tests", "command", "name", "paths"}

func unknownScopeKeys(table map[string]any, allowed []string) []string {
	allowedSet := make(map[string]bool, len(allowed))
	for _, key := range allowed {
		allowedSet[key] = true
	}
	unknown := make([]string, 0)
	for key := range table {
		if !allowedSet[key] {
			unknown = append(unknown, key)
		}
	}
	sort.Strings(unknown)
	return unknown
}

func decodeScopes(tests map[string]any) (ScopeConfig, error) {
	value, ok := tests["scopes"]
	if !ok || value == nil {
		return ScopeConfig{}, nil
	}
	table, ok := value.(map[string]any)
	if !ok {
		return ScopeConfig{}, configError("tests.scopes must be a table")
	}
	if unknown := unknownScopeKeys(table, allowedScopeKeys); len(unknown) > 0 {
		return ScopeConfig{}, unknownConfigError(
			"unknown key(s) in [tests.scopes]: %s (allowed: %s)",
			strings.Join(unknown, ", "), strings.Join(allowedScopeKeys, ", "),
		)
	}
	allowNoTests, _, err := asBool(table, "allow_no_tests", "tests.scopes.allow_no_tests")
	if err != nil {
		return ScopeConfig{}, err
	}
	noTestPaths, _, err := asStringList(table, "no_test_paths", "tests.scopes.no_test_paths")
	if err != nil {
		return ScopeConfig{}, err
	}
	for index, pattern := range noTestPaths {
		if err := validatePathPattern(pattern, fmt.Sprintf("tests.scopes.no_test_paths[%d]", index)); err != nil {
			return ScopeConfig{}, err
		}
	}
	sharedPaths, _, err := asStringList(table, "shared_paths", "tests.scopes.shared_paths")
	if err != nil {
		return ScopeConfig{}, err
	}
	for index, pattern := range sharedPaths {
		if err := validatePathPattern(pattern, fmt.Sprintf("tests.scopes.shared_paths[%d]", index)); err != nil {
			return ScopeConfig{}, err
		}
	}
	rules, err := decodeScopeRules(table)
	if err != nil {
		return ScopeConfig{}, err
	}
	if len(rules) == 0 && len(noTestPaths) == 0 {
		return ScopeConfig{}, configError("tests.scopes must define at least one rule or no_test_paths")
	}
	return ScopeConfig{
		Configured:   true,
		AllowNoTests: allowNoTests,
		NoTestPaths:  noTestPaths,
		SharedPaths:  sharedPaths,
		Rules:        rules,
	}, nil
}

func decodeScopeRules(table map[string]any) ([]ScopeRule, error) {
	value, ok := table["rules"]
	if !ok || value == nil {
		return nil, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, configError("tests.scopes.rules must be an array of tables")
	}
	rules := make([]ScopeRule, 0, len(items))
	seen := make(map[string]bool, len(items))
	for index, item := range items {
		prefix := fmt.Sprintf("tests.scopes.rules[%d]", index)
		raw, ok := item.(map[string]any)
		if !ok {
			return nil, configError("%s must be a table", prefix)
		}
		if unknown := unknownScopeKeys(raw, allowedScopeRuleKeys); len(unknown) > 0 {
			return nil, unknownConfigError(
				"unknown key(s) in %s: %s (allowed: %s)",
				prefix, strings.Join(unknown, ", "), strings.Join(allowedScopeRuleKeys, ", "),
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
			return nil, configError("duplicate scope name in tests.scopes.rules: %s", name)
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
		ruleAllow, _, err := asBool(raw, "allow_no_tests", prefix+".allow_no_tests")
		if err != nil {
			return nil, err
		}
		command, _, err := asStringList(raw, "command", prefix+".command")
		if err != nil {
			return nil, err
		}
		if len(command) == 0 || strings.TrimSpace(command[0]) == "" {
			if !ruleAllow {
				return nil, configError("%s.command must contain an executable unless allow_no_tests = true", prefix)
			}
			command = nil
		}
		rules = append(rules, ScopeRule{
			Name: name, Paths: paths, Command: command, AllowNoTests: ruleAllow,
		})
	}
	return rules, nil
}

func validScopeName(name string) bool {
	for _, char := range name {
		switch {
		case char >= 'a' && char <= 'z',
			char >= 'A' && char <= 'Z',
			char >= '0' && char <= '9',
			char == '.', char == '_', char == '-':
		default:
			return false
		}
	}
	return name != ""
}

func validatePathPattern(pattern, fullKey string) error {
	if strings.TrimSpace(pattern) == "" {
		return configError("%s must be a non-empty relative glob", fullKey)
	}
	if strings.Contains(pattern, "\\") {
		return configError("%s must use forward slashes", fullKey)
	}
	if strings.HasPrefix(pattern, "/") || (len(pattern) >= 2 && pattern[1] == ':') {
		return configError("%s must be a relative path glob", fullKey)
	}
	for _, char := range pattern {
		if char < 0x20 || char == 0x7f {
			return configError("%s must not contain control characters", fullKey)
		}
	}
	for _, segment := range strings.Split(pattern, "/") {
		switch segment {
		case "":
			return configError("%s must be a relative path glob", fullKey)
		case ".":
			return configError("%s must be a normalized path glob", fullKey)
		case "..":
			return configError("%s must stay inside the repository root", fullKey)
		}
	}
	return nil
}
