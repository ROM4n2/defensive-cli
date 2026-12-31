package config

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// GateHygieneConfig holds optional declarative hygiene rules from [gate.hygiene].
type GateHygieneConfig struct {
	ForbidFilenames []string
	MaxLinesByGlob  map[string]int
}

var allowedGateHygieneKeys = []string{"forbid_filenames", "max_lines_by_glob"}

func decodeGateHygiene(gate map[string]any) (GateHygieneConfig, error) {
	value, ok := gate["hygiene"]
	if !ok || value == nil {
		return GateHygieneConfig{}, nil
	}
	table, ok := value.(map[string]any)
	if !ok {
		return GateHygieneConfig{}, configError("gate.hygiene must be a table")
	}
	if unknown := unknownScopeKeys(table, allowedGateHygieneKeys); len(unknown) > 0 {
		return GateHygieneConfig{}, unknownConfigError(
			"unknown key(s) in [gate.hygiene]: %s (allowed: %s)",
			strings.Join(unknown, ", "), strings.Join(allowedGateHygieneKeys, ", "),
		)
	}
	forbid, _, err := asStringList(table, "forbid_filenames", "gate.hygiene.forbid_filenames")
	if err != nil {
		return GateHygieneConfig{}, err
	}
	for index, pattern := range forbid {
		fullKey := fmt.Sprintf("gate.hygiene.forbid_filenames[%d]", index)
		if err := validateForbidFilenamePattern(pattern, fullKey); err != nil {
			return GateHygieneConfig{}, err
		}
	}
	maxLines, err := decodeMaxLinesByGlob(table)
	if err != nil {
		return GateHygieneConfig{}, err
	}
	return GateHygieneConfig{
		ForbidFilenames: forbid,
		MaxLinesByGlob:  maxLines,
	}, nil
}

func validateForbidFilenamePattern(pattern, fullKey string) error {
	if pattern == "" || strings.TrimSpace(pattern) != pattern {
		return configError("%s must be a non-empty pattern without leading/trailing whitespace", fullKey)
	}
	for _, char := range pattern {
		if char < 0x20 || char == 0x7f {
			return configError("%s must not contain control characters", fullKey)
		}
	}
	if strings.HasPrefix(pattern, "re:") {
		expr := strings.TrimPrefix(pattern, "re:")
		if expr == "" {
			return configError("%s must have a non-empty regex after 're:'", fullKey)
		}
		if _, err := regexp.Compile(expr); err != nil {
			return configError("%s has invalid regex %q: %v", fullKey, expr, err)
		}
		return nil
	}
	return validateHygieneGlob(pattern, fullKey)
}

func decodeMaxLinesByGlob(table map[string]any) (map[string]int, error) {
	value, ok := table["max_lines_by_glob"]
	if !ok || value == nil {
		return nil, nil
	}
	rawMap, ok := value.(map[string]any)
	if !ok {
		return nil, configError("gate.hygiene.max_lines_by_glob must be a table mapping globs to positive integers")
	}
	keys := make([]string, 0, len(rawMap))
	for key := range rawMap {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make(map[string]int, len(keys))
	for _, pattern := range keys {
		fullKey := fmt.Sprintf("gate.hygiene.max_lines_by_glob[%q]", pattern)
		if strings.HasPrefix(pattern, "re:") {
			return nil, configError("%s does not support 're:' prefix; use a relative path glob", fullKey)
		}
		if err := validateHygieneGlob(pattern, fullKey); err != nil {
			return nil, err
		}
		limit, ok := rawMap[pattern].(int64)
		if !ok {
			return nil, configError("%s must be a positive integer", fullKey)
		}
		if limit < 1 {
			return nil, configError("%s must be >= 1", fullKey)
		}
		out[pattern] = int(limit)
	}
	return out, nil
}

func validateHygieneGlob(pattern, fullKey string) error {
	if pattern == "" || strings.TrimSpace(pattern) != pattern {
		return configError("%s must be a non-empty relative glob without leading/trailing whitespace", fullKey)
	}
	for _, char := range pattern {
		if char < 0x20 || char == 0x7f {
			return configError("%s must not contain control characters", fullKey)
		}
	}
	if strings.Contains(pattern, "\\") {
		return configError("%s must use forward slashes", fullKey)
	}
	if strings.HasPrefix(pattern, "/") || (len(pattern) >= 2 && pattern[1] == ':') {
		return configError("%s must be a relative path glob", fullKey)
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
	regex, err := compileHygieneGlobRegex(pattern)
	if err != nil {
		return configError("%s has invalid glob %q: %v", fullKey, pattern, err)
	}
	if _, err := regexp.Compile(regex); err != nil {
		return configError("%s has invalid glob %q: %v", fullKey, pattern, err)
	}
	return nil
}

func compileHygieneGlobRegex(pattern string) (string, error) {
	runes := []rune(pattern)
	var out strings.Builder
	out.WriteByte('^')
	for i := 0; i < len(runes); {
		ch := runes[i]
		switch ch {
		case '*':
			if i+1 < len(runes) && runes[i+1] == '*' {
				i += 2
				if i < len(runes) && runes[i] == '/' {
					i++
					out.WriteString("(?:.*/)?")
				} else {
					out.WriteString(".*")
				}
				continue
			}
			out.WriteString("[^/]*")
			i++
		case '?':
			out.WriteString("[^/]")
			i++
		case '[':
			classExpr, next, err := parseGlobCharClass(runes, i)
			if err != nil {
				return "", err
			}
			out.WriteString(classExpr)
			i = next
		default:
			out.WriteString(regexp.QuoteMeta(string(ch)))
			i++
		}
	}
	out.WriteByte('$')
	return out.String(), nil
}

func parseGlobCharClass(runes []rune, start int) (string, int, error) {
	i := start + 1
	if i >= len(runes) {
		return "", 0, fmt.Errorf("unclosed character class")
	}
	var out strings.Builder
	out.WriteByte('[')
	if runes[i] == '!' || runes[i] == '^' {
		out.WriteByte('^')
		i++
	}
	contentStart := i
	for i < len(runes) {
		ch := runes[i]
		if ch == '/' {
			return "", 0, fmt.Errorf("character class must not contain '/'")
		}
		if ch == ']' && i > contentStart {
			out.WriteByte(']')
			return out.String(), i + 1, nil
		}
		if ch == '\\' || ch == '[' {
			out.WriteByte('\\')
		}
		out.WriteRune(ch)
		i++
	}
	return "", 0, fmt.Errorf("unclosed character class")
}
