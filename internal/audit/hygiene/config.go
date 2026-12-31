package hygiene

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type Config struct {
	MaxBytes               int
	MaxSourceLines         int
	WarnSourceLines        int
	MaxSourceLinesPatterns map[string]int
	ForbidFilenames        []string
	MaxLinesByGlob         map[string]int
	LargeFilePatterns      map[string]int
	ContextBudgets         map[string][2]int
	RequireEOLPin          bool
	Ratchet                map[string]int
	RatchetOrder           []string
	Existing               map[string]any
}

func DefaultConfig() Config {
	return Config{
		MaxBytes:               DefaultMaxBytes,
		MaxSourceLines:         DefaultMaxSourceLines,
		WarnSourceLines:        DefaultWarnSourceLines,
		MaxSourceLinesPatterns: map[string]int{},
		MaxLinesByGlob:         map[string]int{},
		LargeFilePatterns:      map[string]int{},
		ContextBudgets:         copyBudgets(DefaultContextBudgets),
		RequireEOLPin:          true,
		Ratchet:                map[string]int{},
		Existing:               map[string]any{},
	}
}

func copyBudgets(source map[string][2]int) map[string][2]int {
	out := make(map[string][2]int, len(source))
	for key, value := range source {
		out[key] = value
	}
	return out
}

func decodeRawMap(data []byte) (map[string]json.RawMessage, error) {
	var top any
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, err
	}
	if _, ok := top.(map[string]any); !ok {
		return nil, errNotObject{}
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

type errNotObject struct{}

func (errNotObject) Error() string { return "not an object" }

func decodeValue(raw json.RawMessage) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

func pyNumber(value any) (float64, bool) {
	switch typed := value.(type) {
	case json.Number:
		number, err := typed.Float64()
		return number, err == nil
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	case bool:
		if typed {
			return 1, true
		}
		return 0, true
	default:
		return 0, false
	}
}

func decodeObjectWithError(data []byte) (map[string]any, map[string]json.RawMessage, error) {
	raw, err := decodeRawMap(data)
	if err != nil {
		return nil, nil, err
	}
	decoded := make(map[string]any, len(raw))
	for key, value := range raw {
		item, decodeErr := decodeValue(value)
		if decodeErr != nil {
			return nil, nil, decodeErr
		}
		decoded[key] = item
	}
	return decoded, raw, nil
}

func ParseConfig(data []byte) (Config, error) {
	if data == nil {
		return DefaultConfig(), nil
	}
	decoded, raw, err := decodeObjectWithError(data)
	if err != nil {
		var notObject errNotObject
		if err == notObject {
			return Config{}, fmt.Errorf("%s must contain a JSON object", ConfigRel)
		}
		return Config{}, fmt.Errorf("%s is not valid JSON: %v", ConfigRel, err)
	}
	cfg := DefaultConfig()
	cfg.Existing = decoded
	if err := parseSourceLinePolicy(&cfg, raw); err != nil {
		return Config{}, err
	}
	if value, ok := decoded["max_bytes"]; ok {
		if number, okNumber := pyNumber(value); okNumber {
			cfg.MaxBytes = int(number)
		}
	}
	if value, ok := decoded["max_source_lines"]; ok {
		if number, okNumber := pyNumber(value); okNumber {
			cfg.MaxSourceLines = int(number)
		}
	}
	if patterns, ok := decoded["large_file_patterns"].(map[string]any); ok {
		for pattern, value := range patterns {
			if limit, okNumber := pyNumber(value); okNumber && limit > 0 {
				cfg.LargeFilePatterns[pattern] = int(limit)
			}
		}
	}
	if budgets, ok := decoded["context_budgets"].(map[string]any); ok {
		for name, value := range budgets {
			pair, okPair := value.([]any)
			if !okPair || len(pair) != 2 {
				continue
			}
			lines, okLines := pyNumber(pair[0])
			size, okSize := pyNumber(pair[1])
			if okLines && okSize {
				cfg.ContextBudgets[name] = [2]int{int(lines), int(size)}
			}
		}
	}
	if value, ok := decoded["require_eol_pin"]; ok {
		if flag, isBool := value.(bool); isBool && !flag {
			cfg.RequireEOLPin = false
		}
	}
	if rawRatchet, ok := raw["ratchet"]; ok {
		ratchet, order := parseRatchetRaw(rawRatchet)
		cfg.Ratchet = ratchet
		cfg.RatchetOrder = order
	}
	return cfg, nil
}

func parseRatchetRaw(raw json.RawMessage) (map[string]int, []string) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	token, err := decoder.Token()
	if err != nil {
		return map[string]int{}, nil
	}
	delim, ok := token.(json.Delim)
	if !ok || delim != '{' {
		return map[string]int{}, nil
	}
	result := map[string]int{}
	order := make([]string, 0)
	seen := map[string]bool{}
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			break
		}
		key, ok := keyToken.(string)
		if !ok {
			return map[string]int{}, nil
		}
		var value any
		if err := decoder.Decode(&value); err != nil {
			return map[string]int{}, nil
		}
		if number, okNumber := pyNumber(value); okNumber && number >= 0 {
			result[key] = int(number)
			if !seen[key] {
				seen[key] = true
				order = append(order, key)
			}
		}
	}
	return result, order
}

var intTokenRE = regexp.MustCompile(`^-?[0-9]+$`)

func ParseModuleBudgets(data []byte) (map[string]int, error) {
	if data == nil {
		return map[string]int{}, nil
	}
	raw, err := decodeRawMap(data)
	if err != nil {
		var notObject errNotObject
		if err == notObject {
			return nil, fmt.Errorf("%s must contain a JSON object", ModuleBudgetsRel)
		}
		return nil, fmt.Errorf("%s is not valid JSON: %v", ModuleBudgetsRel, err)
	}
	keys := make([]string, 0, len(raw))
	for key := range raw {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	budgets := make(map[string]int, len(raw))
	for _, key := range keys {
		if strings.HasPrefix(key, "_") {
			continue
		}
		token := strings.TrimSpace(string(raw[key]))
		if !intTokenRE.MatchString(token) {
			return nil, fmt.Errorf("%s: %s must map to a positive integer", ModuleBudgetsRel, key)
		}
		value, convErr := strconv.Atoi(token)
		if convErr != nil || value <= 0 {
			return nil, fmt.Errorf("%s: %s must map to a positive integer", ModuleBudgetsRel, key)
		}
		budgets[strings.ReplaceAll(key, "\\", "/")] = value
	}
	return budgets, nil
}

func ParseCommittedRatchet(data []byte) (map[string]int, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var loaded any
	if err := decoder.Decode(&loaded); err != nil {
		return nil, fmt.Errorf("committed baseline is not valid JSON: %v", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("committed baseline is not valid JSON: trailing data")
	}
	object, ok := loaded.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("committed baseline must be a JSON object")
	}
	ratchet := map[string]int{}
	if rawRatchet, ok := object["ratchet"]; ok {
		if table, ok := rawRatchet.(map[string]any); ok {
			for key, value := range table {
				if number, okNumber := pyNumber(value); okNumber && number >= 0 {
					ratchet[key] = int(number)
				}
			}
		}
	}
	return ratchet, nil
}
