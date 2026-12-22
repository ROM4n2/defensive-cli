// Package hygiene owns the repository hygiene rules and their thresholds.
package hygiene

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ROM4n2/defensive-cli/go/internal/audit/leak"
)

const (
	DefaultMaxBytes       = 500 * 1024
	DefaultMaxSourceLines = 1000
	ConfigRel             = "data/repo_hygiene.json"
	ModuleBudgetsRel      = "data/module_budgets.json"
	RootScope             = "<root>"
)

var DefaultContextBudgets = map[string][2]int{
	"AGENTS.md": {80, 8 * 1024},
}

var requiredGitattributesPins = []string{".githooks/** text eol=lf"}

var sourceSuffixes = map[string]bool{
	".py": true, ".typ": true, ".sh": true, ".ts": true, ".tsx": true,
	".js": true, ".jsx": true, ".go": true, ".rs": true,
}

var ratchetCategories = map[string]bool{
	"ABS_PATH": true, "BLOAT": true, "LARGE": true, "BUDGET": true,
}

var (
	conflictRE = regexp.MustCompile(`^(?:<{7} |>{7} |={7}$)`)
	hostPathRE = regexp.MustCompile(`(?:^|[^A-Za-z0-9_])[A-Za-z]:(?:/|\\{1,2})(?:Users|Code|WorkSpace|Obsidian|Desktop|Documents|Downloads|AppData|ProgramData|Program Files|Java|Android)(?:/|\\{1,2}|$)` +
		`|(?:^|[\s"'` + "`" + `(])(?:/Users/[A-Za-z0-9._-]+/|/home/[A-Za-z0-9._-]+/|/[cde]/(?:Users|Code|WorkSpace)/)` +
		`|file:///(?:[A-Za-z]:|Users/|home/)`)
)

type Config struct {
	MaxBytes          int
	MaxSourceLines    int
	LargeFilePatterns map[string]int
	ContextBudgets    map[string][2]int
	RequireEOLPin     bool
	Ratchet           map[string]int
	RatchetOrder      []string
	Existing          map[string]any
}

func DefaultConfig() Config {
	return Config{
		MaxBytes:          DefaultMaxBytes,
		MaxSourceLines:    DefaultMaxSourceLines,
		LargeFilePatterns: map[string]int{},
		ContextBudgets:    copyBudgets(DefaultContextBudgets),
		RequireEOLPin:     true,
		Ratchet:           map[string]int{},
		Existing:          map[string]any{},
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

func CompareRatchet(committed map[string]int, current Config) []string {
	raised := make([]string, 0)
	for _, key := range current.RatchetOrder {
		value := current.Ratchet[key]
		base := committed[key]
		if value > base {
			raised = append(raised, fmt.Sprintf("%s: %d -> %d", key, base, value))
		}
	}
	return raised
}

type Finding struct {
	Tag     string
	Rel     string
	Line    int
	Detail  string
	OmitRel bool
}

func (f Finding) String() string {
	if f.OmitRel {
		return fmt.Sprintf("[%s] %s", f.Tag, f.Detail)
	}
	if f.Line > 0 {
		return fmt.Sprintf("[%s] %s:%d: %s", f.Tag, f.Rel, f.Line, f.Detail)
	}
	return fmt.Sprintf("[%s] %s: %s", f.Tag, f.Rel, f.Detail)
}

type SyntaxIssue struct {
	Line    int
	Message string
}

type BlobContext struct {
	Config        Config
	ModuleBudgets map[string]int
	BrokenSymlink bool
	PythonSyntax  func(rel, text string) *SyntaxIssue
}

func pySuffix(name string) string {
	base := name
	if index := strings.LastIndex(base, "/"); index >= 0 {
		base = base[index+1:]
	}
	if base == "" || base == "." || base == ".." {
		return ""
	}
	index := strings.LastIndex(base, ".")
	if index <= 0 {
		return ""
	}
	return strings.ToLower(base[index:])
}

func decodeUTF8Replace(data []byte) string {
	if utf8.Valid(data) {
		return string(data)
	}
	var builder strings.Builder
	builder.Grow(len(data))
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		if r == utf8.RuneError && size == 1 {
			builder.WriteRune(utf8.RuneError)
			data = data[1:]
			continue
		}
		builder.WriteRune(r)
		data = data[size:]
	}
	return builder.String()
}

// Lines splits like Python str.splitlines for the Unicode line boundaries used by the gate.
func Lines(text string) []string {
	return splitLines(text)
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	runes := []rune(text)
	lines := make([]string, 0, strings.Count(text, "\n")+1)
	start := 0
	for index := 0; index < len(runes); index++ {
		char := runes[index]
		switch char {
		case '\n', '\v', '\f', '\x1c', '\x1d', '\x1e', '\u0085', '\u2028', '\u2029':
			lines = append(lines, string(runes[start:index]))
			start = index + 1
		case '\r':
			lines = append(lines, string(runes[start:index]))
			if index+1 < len(runes) && runes[index+1] == '\n' {
				index++
			}
			start = index + 1
		}
	}
	if start < len(runes) {
		lines = append(lines, string(runes[start:]))
	}
	return lines
}

func sizeLimit(normRel string, maxBytes int, patterns map[string]int) int {
	limit := maxBytes
	for pattern, patternLimit := range patterns {
		if leak.PathPatternMatch(normRel, pattern) {
			if patternLimit > limit {
				limit = patternLimit
			}
		}
	}
	return limit
}

func CheckBlob(rel string, data []byte, ctx BlobContext) []Finding {
	normRel := strings.ReplaceAll(rel, "\\", "/")
	findings := make([]Finding, 0)
	if ctx.BrokenSymlink {
		findings = append(findings, Finding{Tag: "SYMLINK", Rel: normRel, Detail: "broken symbolic link"})
	}
	limit := 8192
	if len(data) < limit {
		limit = len(data)
	}
	binary := bytes.IndexByte(data[:limit], 0) >= 0
	text := ""
	if !binary {
		text = decodeUTF8Replace(data)
	}
	sizeLimitValue := sizeLimit(normRel, ctx.Config.MaxBytes, ctx.Config.LargeFilePatterns)
	if len(data) > sizeLimitValue && !strings.Contains(text, "git:allow-large-file") {
		sizeKB := (len(data) + 1023) / 1024
		findings = append(findings, Finding{
			Tag: "LARGE", Rel: normRel,
			Detail: fmt.Sprintf("%d KB exceeds %d KB cap (split/ignore or add 'git:allow-large-file')", sizeKB, sizeLimitValue/1024),
		})
	}
	if binary {
		return findings
	}
	lines := splitLines(text)
	nlines := len(lines)
	suffix := pySuffix(normRel)
	if sourceSuffixes[suffix] && nlines > ctx.Config.MaxSourceLines && !strings.Contains(text, "git:allow-bloat") {
		findings = append(findings, Finding{
			Tag: "BLOAT", Rel: normRel,
			Detail: fmt.Sprintf("%d lines exceeds %d-line limit (split module or add 'git:allow-bloat')", nlines, ctx.Config.MaxSourceLines),
		})
	}
	if budget, ok := ctx.Config.ContextBudgets[normRel]; ok {
		maxLines, maxBytes := budget[0], budget[1]
		if nlines > maxLines || len(data) > maxBytes {
			findings = append(findings, Finding{
				Tag: "BUDGET", Rel: normRel,
				Detail: fmt.Sprintf("%d lines / %d bytes exceeds %d lines / %d bytes context budget", nlines, len(data), maxLines, maxBytes),
			})
		}
	}
	if declared, ok := ctx.ModuleBudgets[normRel]; ok && nlines > declared {
		findings = append(findings, Finding{
			Tag: "MODULE_BUDGET", Rel: normRel,
			Detail: fmt.Sprintf("%d lines exceeds the declared %d-line architecture budget (%s)", nlines, declared, ModuleBudgetsRel),
		})
	}
	for index, line := range lines {
		lineno := index + 1
		if !strings.Contains(line, "git:allow-conflict-marker") && conflictRE.MatchString(line) {
			findings = append(findings, Finding{Tag: "CONFLICT", Rel: normRel, Line: lineno, Detail: "unresolved merge conflict marker"})
		}
		if !strings.Contains(line, "git:allow-abs-path") && hostPathRE.MatchString(line) {
			findings = append(findings, Finding{
				Tag: "ABS_PATH", Rel: normRel, Line: lineno,
				Detail: "hardcoded machine-local absolute path (use relative path or add 'git:allow-abs-path')",
			})
		}
	}
	if suffix == ".py" {
		if ctx.PythonSyntax == nil {
			findings = append(findings, Finding{
				Tag: "SYNTAX_UNAVAILABLE", Rel: normRel,
				Detail: "Python syntax check requires an approved parser dependency; refusing to pass unchecked",
			})
		} else if issue := ctx.PythonSyntax(normRel, text); issue != nil {
			findings = append(findings, Finding{Tag: "SYNTAX", Rel: normRel, Line: issue.Line, Detail: issue.Message})
		}
	}
	return findings
}

func StaleModuleBudgets(paths []string, moduleBudgets map[string]int, existingFiles map[string]bool) []Finding {
	if len(moduleBudgets) == 0 {
		return nil
	}
	known := make(map[string]bool, len(paths))
	for _, rel := range paths {
		known[strings.ReplaceAll(rel, "\\", "/")] = true
	}
	for rel := range moduleBudgets {
		if existingFiles[rel] {
			known[rel] = true
		}
	}
	stale := make([]string, 0)
	for rel := range moduleBudgets {
		if !known[rel] {
			stale = append(stale, rel)
		}
	}
	sort.Strings(stale)
	findings := make([]Finding, 0, len(stale))
	for _, rel := range stale {
		findings = append(findings, Finding{
			Tag: "MODULE_BUDGET", Rel: rel,
			Detail: fmt.Sprintf("declared in %s but not tracked (remove the entry or restore the module)", ModuleBudgetsRel),
		})
	}
	return findings
}

func CheckGitattributesPins(usesGithooks bool, lines []string, requireEOLPin bool) []Finding {
	if !requireEOLPin || !usesGithooks {
		return nil
	}
	present := make(map[string]bool, len(lines))
	for _, line := range lines {
		present[strings.TrimSpace(line)] = true
	}
	if len(present) == 0 {
		return []Finding{{
			Tag: "EOL_PIN", OmitRel: true,
			Detail: "no attributes source found: " + strings.Join(requiredGitattributesPins, ", "),
		}}
	}
	findings := make([]Finding, 0)
	for _, pin := range requiredGitattributesPins {
		if !present[pin] {
			findings = append(findings, Finding{Tag: "EOL_PIN", OmitRel: true, Detail: "no attributes source carries pin: " + pin})
		}
	}
	return findings
}

func BucketKey(f Finding) (string, bool) {
	if !ratchetCategories[f.Tag] {
		return "", false
	}
	path := strings.ReplaceAll(strings.TrimSpace(f.Rel), "\\", "/")
	scope := RootScope
	if index := strings.Index(path, "/"); index >= 0 {
		scope = path[:index]
	}
	return f.Tag + "|" + scope, true
}

func ApplyBaselineTolerance(findings []Finding, ratchet map[string]int) ([]Finding, map[string][2]int) {
	seen := map[string]int{}
	absorbed := map[string]int{}
	kept := make([]Finding, 0, len(findings))
	for _, finding := range findings {
		key, ok := BucketKey(finding)
		if !ok {
			kept = append(kept, finding)
			continue
		}
		seen[key]++
		if seen[key] <= ratchet[key] {
			absorbed[key]++
			continue
		}
		kept = append(kept, finding)
	}
	keys := make([]string, 0, len(absorbed))
	for key := range absorbed {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	report := make(map[string][2]int, len(keys))
	for _, key := range keys {
		report[key] = [2]int{absorbed[key], seen[key]}
	}
	return kept, report
}

func SuppressionTail(report map[string][2]int) string {
	if len(report) == 0 {
		return ""
	}
	keys := make([]string, 0, len(report))
	for key := range report {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		pair := report[key]
		parts = append(parts, fmt.Sprintf("%s %d/%d", key, pair[0], pair[1]))
	}
	return " (baseline tolerated: " + strings.Join(parts, ", ") + ")"
}

func CountBaselineBuckets(findings []Finding) map[string]int {
	counts := map[string]int{}
	for _, finding := range findings {
		if key, ok := BucketKey(finding); ok {
			counts[key]++
		}
	}
	return counts
}

func SortedBucketKeys(counts map[string]int) []string {
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func BuildBaselinePayload(existing map[string]any, buckets map[string]int, commit string) ([]byte, error) {
	payload := make(map[string]any, len(existing)+2)
	for key, value := range existing {
		if key == "ratchet" || key == "_provenance" {
			continue
		}
		payload[key] = value
	}
	payload["ratchet"] = buckets
	payload["_provenance"] = map[string]any{
		"measured_at_commit": commit,
		"note": "Self-measured by --emit-baseline; each CATEGORY|scope bucket may only decrease " +
			"(see --ratchet-guard). Unlisted buckets allow zero findings.",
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

func IntValue(value any) (int, bool) {
	number, ok := pyNumber(value)
	if !ok {
		return 0, false
	}
	return int(math.Trunc(number)), true
}
