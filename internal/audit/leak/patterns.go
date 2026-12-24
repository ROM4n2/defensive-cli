// Package leak owns parser-free secret, private-path and machine-path leak rules.
package leak

import (
	"fmt"
	"path"
	"regexp"
	"runtime"
	"strings"
	"unicode/utf8"
)

type secretPattern struct {
	re     *regexp.Regexp
	label  string
	prefix string // Literal prefix used to withhold incomplete output.
}

var pemPrivateKeyBegin = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)

// Order is the response order of the Python gate.
var secretPatterns = []secretPattern{
	{regexp.MustCompile(`sk-[A-Za-z0-9]{20,}`), "OpenAI/Anthropic key", "sk-"},
	{regexp.MustCompile(`AKIA[A-Z0-9]{16}`), "AWS Access Key ID", "AKIA"},
	{regexp.MustCompile(`ghp_[A-Za-z0-9]{36}`), "GitHub PAT (classic)", "ghp_"},
	{regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`), "GitHub PAT (fine-grained)", "github_pat_"},
	{regexp.MustCompile(`AIza[A-Za-z0-9_-]{30,}`), "Google API Key", "AIza"},
	{regexp.MustCompile(`xox[baprs]-[A-Za-z0-9-]{10,}`), "Slack token", "xox"},
	{regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`), "JWT", "eyJ"},
	{pemPrivateKeyBegin, "PEM private key", "-----BEGIN "},
}

var (
	pkmKeywordRE = regexp.MustCompile(`\b(?:coding-vault-search|search_vault|save_inbox_draft|find_similar_drafts|promote_inbox_draft|99-Inbox|WORKMEMORY)\b|\.vault-exec-ledger\.json`) // dfs-leak-ignore
	hostPathRE   = regexp.MustCompile(`(?:^|[^A-Za-z0-9_])[A-Za-z]:(?:/|\\{1,2})(?:Users|Code|WorkSpace|Obsidian|Desktop|Documents|Downloads|AppData|ProgramData|Program Files|Java|Android)(?:/|\\{1,2}|$)` +
		`|(?:^|[\s"'` + "`" + `(])(?:/Users/[A-Za-z0-9._-]+/|/home/[A-Za-z0-9._-]+/|/[cde]/(?:Users|Code|WorkSpace)/)` +
		`|file:///(?:[A-Za-z]:|Users/|home/)`)
	placeholderExemptRE = regexp.MustCompile(`<user>|\$HOME|\$\{HOME\}`)
)

var fixtureDirs = []string{"tests/fixtures/", "testdata/"}

var magicCandidateSuffixes = []string{
	".jks", ".b64", ".keystore", ".p12", ".pfx", ".der",
	".cer", ".p8", ".dat", ".bin", ".key", ".pem",
}

var sensitiveNamePatterns = []string{
	".env",
	"*.env",
	"*.secret",
	"*credentials*",
	"*.pem",
	"*.key",
	"*id_rsa*",
	"*id_ed25519*",
	"*.jks",
	"*.jks.b64",
	"*.keystore",
	"*.p12",
	"*.pfx",
	"*signing.properties",
	"*keystore.properties",
}

var privateExact = map[string]bool{
	".dfs":                    true,
	".worktrees":              true,
	".vault-exec-ledger.json": true, // dfs-leak-ignore
}

var privatePrefixes = []string{".dfs/", ".worktrees/", "WORKMEMORY/"} // dfs-leak-ignore

type Allowlist struct {
	PathGlobs   []string
	LineRegexes []*regexp.Regexp
}

func DefaultAllowlist() Allowlist {
	return Allowlist{}
}

func ParseAllowlist(data []byte, source string) (Allowlist, error) {
	allow := Allowlist{}
	text := decodeUTF8Replace(data)
	for index, raw := range splitLines(text) {
		entry := strings.TrimSpace(raw)
		if entry == "" || strings.HasPrefix(entry, "#") {
			continue
		}
		if strings.HasPrefix(entry, "path:") {
			allow.PathGlobs = append(allow.PathGlobs, strings.TrimSpace(entry[len("path:"):]))
			continue
		}
		compiled, err := regexp.Compile(entry)
		if err != nil {
			return Allowlist{}, fmt.Errorf("invalid regex in %s:%d: %v", source, index+1, err)
		}
		allow.LineRegexes = append(allow.LineRegexes, compiled)
	}
	return allow, nil
}

func CompileExtraPatterns(specs []string) ([]*regexp.Regexp, error) {
	result := make([]*regexp.Regexp, 0, len(specs))
	for _, spec := range specs {
		compiled, err := regexp.Compile(spec)
		if err != nil {
			return nil, fmt.Errorf("invalid leak regex '%s': %v", spec, err)
		}
		result = append(result, compiled)
	}
	return result, nil
}

func (a Allowlist) PathExempt(rel string) bool {
	norm := normalizeRel(rel)
	for _, prefix := range fixtureDirs {
		if strings.HasPrefix(norm, prefix) || strings.Contains(norm, "/"+prefix) {
			return true
		}
	}
	for _, pattern := range a.PathGlobs {
		if fnmatch(pattern, norm) || norm == pattern || (strings.HasSuffix(pattern, "/") && strings.HasPrefix(norm, pattern)) {
			return true
		}
	}
	return false
}

func (a Allowlist) LineExempt(line string) bool {
	for _, marker := range []string{"dfs-leak-ignore", "git:allow-secret", "git:allow-abs-path"} {
		if strings.Contains(line, marker) {
			return true
		}
	}
	for _, pattern := range a.LineRegexes {
		if pattern.MatchString(line) {
			return true
		}
	}
	return false
}

func normalizeRel(rel string) string {
	norm := strings.ReplaceAll(rel, "\\", "/")
	for strings.HasPrefix(norm, "./") {
		norm = norm[2:]
	}
	return norm
}

func IsPrivatePath(rel string) bool {
	norm := normalizeRel(rel)
	if privateExact[norm] {
		return true
	}
	for _, prefix := range privatePrefixes {
		if strings.HasPrefix(norm, prefix) {
			return true
		}
	}
	return false
}

func IsSensitiveFilename(rel string) bool {
	norm := normalizeRel(rel)
	name := path.Base(norm)
	for _, suffix := range []string{".example", ".sample", ".template"} {
		if strings.HasSuffix(name, suffix) {
			return false
		}
	}
	for _, pattern := range sensitiveNamePatterns {
		if fnmatch(pattern, name) || fnmatch(pattern, norm) {
			return true
		}
	}
	return false
}

func detectMagicHeader(rel string, header []byte) string {
	lower := strings.ToLower(strings.ReplaceAll(rel, "\\", "/"))
	candidate := false
	for _, suffix := range magicCandidateSuffixes {
		if strings.HasSuffix(lower, suffix) {
			candidate = true
			break
		}
	}
	if !candidate {
		return ""
	}
	if strings.HasPrefix(string(header), "\xfe\xed\xfe\xed") {
		return "Java KeyStore (magic 0xFEEDFEED)"
	}
	if strings.HasPrefix(string(header), "\xce\xce\xce\xce") {
		return "Java KeyStore (magic 0xCECECECE)"
	}
	if len(header) >= 2 && header[0] == 0x30 && (header[1] == 0x80 || header[1] == 0x81 || header[1] == 0x82) {
		return "DER / PKCS#12 container"
	}
	if strings.HasPrefix(string(header), "-----BEGIN ") && strings.Contains(string(header), "PRIVATE KEY") {
		return "PEM private key"
	}
	return ""
}

func detectMagicHeaderRaw(rel string, blob []byte) string {
	header := blob
	if len(header) > 64 {
		header = header[:64]
	}
	return detectMagicHeader(rel, header)
}

func containsNulPrefix(blob []byte) bool {
	limit := 8192
	if len(blob) < limit {
		limit = len(blob)
	}
	for _, b := range blob[:limit] {
		if b == 0 {
			return true
		}
	}
	return false
}

func scanTextLine(line string, allowlist Allowlist, extra []*regexp.Regexp) (string, string, bool) {
	if allowlist.LineExempt(line) {
		return "", "", false
	}
	for _, pattern := range secretPatterns {
		if pattern.re.MatchString(line) {
			return "LINE", pattern.label, true
		}
	}
	for _, pattern := range extra {
		if loc := pattern.FindStringIndex(line); loc != nil {
			matched := line[loc[0]:loc[1]]
			return "CUSTOM", fmt.Sprintf("repository rule '%s' matched %s", pattern.String(), pyRepr(matched)), true
		}
	}
	if loc := pkmKeywordRE.FindStringIndex(line); loc != nil {
		return "PKM", fmt.Sprintf("private vault/tooling reference '%s'", line[loc[0]:loc[1]]), true
	}
	if hostPathRE.MatchString(line) && !placeholderExemptRE.MatchString(line) {
		return "ABS_PATH", "hardcoded machine-local absolute path", true
	}
	return "", "", false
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

func normCase(value string) string {
	if runtime.GOOS == "windows" {
		value = strings.ReplaceAll(value, "/", "\\")
		return strings.ToLower(value)
	}
	return value
}

func fnmatch(pattern, name string) bool {
	compiled, err := regexp.Compile(fnmatchPattern(normCase(pattern)))
	if err != nil {
		return false
	}
	return compiled.MatchString(normCase(name))
}

func fnmatchPattern(pattern string) string {
	var builder strings.Builder
	builder.WriteString(`(?s)\A`)
	for index := 0; index < len(pattern); index++ {
		char := pattern[index]
		switch char {
		case '*':
			builder.WriteString(".*")
		case '?':
			builder.WriteString(".")
		case '[':
			next := index + 1
			if next < len(pattern) && pattern[next] == '!' {
				next++
			}
			if next < len(pattern) && pattern[next] == ']' {
				next++
			}
			for next < len(pattern) && pattern[next] != ']' {
				next++
			}
			if next >= len(pattern) {
				builder.WriteString(`\[`)
				continue
			}
			stuff := pattern[index+1 : next]
			if strings.HasPrefix(stuff, "!") {
				stuff = "^" + stuff[1:]
			}
			stuff = strings.ReplaceAll(stuff, `\`, `\\`)
			builder.WriteString("[" + stuff + "]")
			index = next
		default:
			builder.WriteString(regexp.QuoteMeta(string(char)))
		}
	}
	builder.WriteString(`\z`)
	return builder.String()
}

// PathPatternMatch mirrors PurePosixPath(norm_rel).match(pattern): relative patterns
// match right-anchored path segments; `**` behaves like `*` within one segment.
func PathPatternMatch(rel, pattern string) bool {
	pathParts := splitPathParts(normalizeRel(rel))
	patternParts := splitPathParts(pattern)
	if len(patternParts) == 0 {
		return false
	}
	if strings.HasPrefix(pattern, "/") {
		if len(pathParts) != len(patternParts) {
			return false
		}
		for index := range patternParts {
			if !segmentMatch(pathParts[index], patternParts[index]) {
				return false
			}
		}
		return true
	}
	if len(patternParts) > len(pathParts) {
		return false
	}
	offset := len(pathParts) - len(patternParts)
	for index := range patternParts {
		if !segmentMatch(pathParts[offset+index], patternParts[index]) {
			return false
		}
	}
	return true
}

func splitPathParts(value string) []string {
	raw := strings.Split(value, "/")
	parts := make([]string, 0, len(raw))
	for _, part := range raw {
		if part == "" || part == "." {
			continue
		}
		parts = append(parts, part)
	}
	return parts
}

func segmentMatch(segment, pattern string) bool {
	compiled, err := regexp.Compile(fnmatchPattern(pattern))
	if err != nil {
		return false
	}
	return compiled.MatchString(segment)
}

func pyRepr(value string) string {
	quote := byte('\'')
	if strings.ContainsRune(value, '\'') && !strings.ContainsRune(value, '"') {
		quote = '"'
	}
	var builder strings.Builder
	builder.WriteByte(quote)
	for _, char := range value {
		switch char {
		case '\\':
			builder.WriteString(`\\`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		case rune(quote):
			builder.WriteByte('\\')
			builder.WriteRune(char)
		default:
			if char < 32 || char == 127 {
				fmt.Fprintf(&builder, `\x%02x`, char)
			} else {
				builder.WriteRune(char)
			}
		}
	}
	builder.WriteByte(quote)
	return builder.String()
}
