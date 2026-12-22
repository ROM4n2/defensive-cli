// Package structure owns the Python structure gate's configuration and ratings.
// The syntax/AST analysis depends on an approved parser dependency; until then the
// parser-free rules here (config parsing, eligibility, ratchet guard) are active.
package structure

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

const ConfigRel = "data/repo_structure.json"

type DefaultEntry struct {
	Key   string
	Value int
}

var DefaultsOrder = []DefaultEntry{
	{"max_fanout", 12},
	{"max_function_lines", 60},
	{"max_nesting", 4},
	{"max_methods", 20},
	{"max_cycle_length", 0},
	{"max_dup_lines", 0},
	{"require_test_for_src", 0},
	{"max_dead_exports", -1},
	{"allowed_cycle", 0},
	{"allowed_fanout", 0},
	{"allowed_func_len", 0},
	{"allowed_nest", 0},
	{"allowed_class", 0},
	{"allowed_stub", 0},
	{"allowed_vacuous_test", 0},
}

var RatchetKeys = []string{
	"allowed_cycle",
	"allowed_fanout",
	"allowed_func_len",
	"allowed_nest",
	"allowed_class",
	"allowed_stub",
	"allowed_vacuous_test",
}

var TagKeys = map[string]string{
	"[CYCLE]":        "allowed_cycle",
	"[FANOUT]":       "allowed_fanout",
	"[FUNC_LEN]":     "allowed_func_len",
	"[NEST]":         "allowed_nest",
	"[CLASS]":        "allowed_class",
	"[STUB]":         "allowed_stub",
	"[VACUOUS_TEST]": "allowed_vacuous_test",
}

var skipDirs = map[string]bool{
	".git": true, ".venv": true, "venv": true, "node_modules": true,
	"__pycache__": true, ".mypy_cache": true, ".pytest_cache": true,
	"build": true, "dist": true, ".tox": true, ".eggs": true,
	"site-packages": true, ".worktrees": true,
}

type Config struct {
	Values map[string]int
}

func DefaultConfig() Config {
	values := make(map[string]int, len(DefaultsOrder))
	for _, entry := range DefaultsOrder {
		values[entry.Key] = entry.Value
	}
	return Config{Values: values}
}

func ParseConfig(data []byte) (Config, error) {
	cfg := DefaultConfig()
	if data == nil {
		return cfg, nil
	}
	var loaded any
	if err := json.Unmarshal(data, &loaded); err != nil {
		return Config{}, fmt.Errorf("%s is not valid JSON: %v", ConfigRel, err)
	}
	object, ok := loaded.(map[string]any)
	if !ok {
		return Config{}, fmt.Errorf("%s must contain a JSON object", ConfigRel)
	}
	for _, entry := range DefaultsOrder {
		value, present := object[entry.Key]
		if !present {
			continue
		}
		if _, isBool := value.(bool); isBool {
			continue
		}
		number, okNumber := value.(float64)
		if !okNumber || number < 0 {
			continue
		}
		cfg.Values[entry.Key] = int(number)
	}
	return cfg, nil
}

func EqualConfig(a, b Config) bool {
	if len(a.Values) != len(b.Values) {
		return false
	}
	for key, value := range a.Values {
		if b.Values[key] != value {
			return false
		}
	}
	return true
}

func SkipDir(name string) bool {
	return skipDirs[name]
}

func IsPythonPath(rel string) bool {
	norm := strings.ReplaceAll(rel, "\\", "/")
	parts := strings.Split(norm, "/")
	filtered := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		filtered = append(filtered, part)
	}
	if len(filtered) == 0 {
		return false
	}
	name := filtered[len(filtered)-1]
	if !strings.HasSuffix(name, ".py") {
		return false
	}
	for _, parent := range filtered[:len(filtered)-1] {
		if skipDirs[parent] {
			return false
		}
	}
	return true
}

func ParseCommittedConfig(data []byte) (map[string]int, error) {
	var loaded any
	if err := json.Unmarshal(data, &loaded); err != nil {
		return nil, fmt.Errorf("committed baseline is not valid JSON: %v", err)
	}
	object, ok := loaded.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("committed baseline must be a JSON object")
	}
	result := make(map[string]int, len(RatchetKeys))
	for _, key := range RatchetKeys {
		value, present := object[key]
		if !present || value == nil {
			continue
		}
		switch typed := value.(type) {
		case float64:
			result[key] = int(typed)
		case bool:
			if typed {
				result[key] = 1
			} else {
				result[key] = 0
			}
		}
	}
	return result, nil
}

func CompareRatchet(committed map[string]int, current Config) []string {
	raised := make([]string, 0)
	for _, key := range RatchetKeys {
		value := current.Values[key]
		base := committed[key]
		if value > base {
			raised = append(raised, fmt.Sprintf("%s: %d -> %d", key, base, value))
		}
	}
	return raised
}

func UnavailableReason(moduleCount int) (string, string) {
	return fmt.Sprintf(
			"structure: Python structure audit is unavailable without an approved parser (%d Python module(s) found); refusing to pass unchecked",
			moduleCount,
		),
		"use dfs-cli v4.5.0 until the Python parser dependency is approved and integrated."
}

// ZeroBaselinePayload writes a baseline for a tree with zero Python modules, where every
// default class is deterministically clean without parsing.
func ZeroBaselinePayload(current Config, commit string) ([]byte, error) {
	payload := make(map[string]any, len(RatchetKeys)+len(DefaultsOrder)+1)
	for _, key := range RatchetKeys {
		payload[key] = 0
	}
	for _, entry := range DefaultsOrder {
		if _, exists := payload[entry.Key]; !exists {
			payload[entry.Key] = current.Values[entry.Key]
		}
	}
	payload["_provenance"] = map[string]any{
		"measured_at_commit": commit,
		"note":               "Self-measured by --emit-baseline; allowed_* may only decrease (see --ratchet-guard).",
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(payload); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}
