// Package hygiene owns the repository hygiene rules and their thresholds.
package hygiene

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/ROM4n2/defensive-cli/v5/internal/audit/leak"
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
	SourceWarning func(rel, detail string)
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
	findings = append(findings, checkForbidFilenames(normRel, ctx.Config.ForbidFilenames)...)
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
	findings = append(findings, checkSourceLines(normRel, text, nlines, sourceSuffixes[suffix], ctx)...)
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
