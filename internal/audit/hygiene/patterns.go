package hygiene

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

// globToRegex converts a normalized relative glob (supporting **, *, ?, and
// [...] character classes) into an anchored Go regular expression.
func globToRegex(pattern string) (string, error) {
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
			classExpr, next, err := globCharClass(runes, i)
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

func globCharClass(runes []rune, start int) (string, int, error) {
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

// matchHygieneGlob matches a glob against the file basename when pattern has no
// '/', or against the full normalized repo-relative path otherwise.
func matchHygieneGlob(rel, pattern string) (bool, error) {
	normRel := strings.ReplaceAll(rel, "\\", "/")
	regex, err := globToRegex(pattern)
	if err != nil {
		return false, err
	}
	compiled, err := regexp.Compile(regex)
	if err != nil {
		return false, err
	}
	target := normRel
	if !strings.Contains(pattern, "/") {
		target = path.Base(normRel)
	}
	return compiled.MatchString(target), nil
}

func matchForbidPattern(rel, pattern string) (bool, error) {
	normRel := strings.ReplaceAll(rel, "\\", "/")
	if strings.HasPrefix(pattern, "re:") {
		expr := strings.TrimPrefix(pattern, "re:")
		if expr == "" {
			return false, fmt.Errorf("empty regex after 're:'")
		}
		compiled, err := regexp.Compile(expr)
		if err != nil {
			return false, err
		}
		target := path.Base(normRel)
		if strings.Contains(expr, "/") {
			target = normRel
		}
		return compiled.MatchString(target), nil
	}
	return matchHygieneGlob(normRel, pattern)
}

func checkForbidFilenames(normRel string, patterns []string) []Finding {
	for _, pattern := range patterns {
		matched, err := matchForbidPattern(normRel, pattern)
		if err != nil {
			return []Finding{{
				Tag:    "FORBID_NAME",
				Rel:    normRel,
				Detail: fmt.Sprintf("invalid forbid_filenames pattern %q: %v", pattern, err),
			}}
		}
		if matched {
			return []Finding{{
				Tag:    "FORBID_NAME",
				Rel:    normRel,
				Detail: fmt.Sprintf("filename matches forbidden pattern %q (rename file or update [gate.hygiene].forbid_filenames)", pattern),
			}}
		}
	}
	return nil
}
