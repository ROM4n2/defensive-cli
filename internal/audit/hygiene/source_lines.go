package hygiene

import (
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/ROM4n2/defensive-cli/v5/internal/audit/leak"
)

const DefaultWarnSourceLines = 500

func positiveLineLimit(raw json.RawMessage, key string) (int, error) {
	token := strings.TrimSpace(string(raw))
	value, err := strconv.Atoi(token)
	if !intTokenRE.MatchString(token) || err != nil || value <= 0 {
		return 0, fmt.Errorf("%s: %s must be a positive integer", ConfigRel, key)
	}
	return value, nil
}

func parseSourceLinePolicy(cfg *Config, raw map[string]json.RawMessage) error {
	if value, ok := raw["warn_source_lines"]; ok {
		limit, err := positiveLineLimit(value, "warn_source_lines")
		if err != nil {
			return err
		}
		cfg.WarnSourceLines = limit
	}
	value, ok := raw["max_source_lines_patterns"]
	if !ok {
		return nil
	}
	patterns, err := decodeRawMap(value)
	if err != nil {
		return fmt.Errorf("%s: max_source_lines_patterns must be an object of path patterns and positive integers", ConfigRel)
	}
	keys := make([]string, 0, len(patterns))
	for key := range patterns {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if !validSourcePattern(key) {
			return fmt.Errorf("%s: invalid max_source_lines_patterns path pattern %q", ConfigRel, key)
		}
		limit, err := positiveLineLimit(patterns[key], fmt.Sprintf("max_source_lines_patterns[%q]", key))
		if err != nil {
			return err
		}
		cfg.MaxSourceLinesPatterns[key] = limit
	}
	return nil
}

func validSourcePattern(pattern string) bool {
	if strings.TrimSpace(pattern) != pattern || pattern == "" || strings.ContainsAny(pattern, "\\\x00") {
		return false
	}
	for _, segment := range strings.Split(pattern, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
		if _, err := path.Match(segment, ""); err != nil {
			return false
		}
	}
	return true
}

// Full literal repository paths override glob matches. Otherwise, the strictest
// matching cap wins. No pattern match leaves the existing global limit intact.
func sourceLineLimit(rel string, cfg Config) int {
	limit, _ := resolveSourceLineLimit(rel, cfg)
	return limit
}

func resolveSourceLineLimit(rel string, cfg Config) (int, bool) {
	exactCap := 0
	if limit, ok := cfg.MaxSourceLinesPatterns[rel]; ok && limit > 0 {
		exactCap = limit
	}
	if !strings.ContainsAny(rel, "*?[") {
		if limit, ok := cfg.MaxLinesByGlob[rel]; ok && limit > 0 && (exactCap == 0 || limit < exactCap) {
			exactCap = limit
		}
	}
	if exactCap > 0 {
		return exactCap, true
	}
	cap := 0
	for pattern, limit := range cfg.MaxSourceLinesPatterns {
		if limit > 0 && leak.PathPatternMatch(rel, pattern) && (cap == 0 || limit < cap) {
			cap = limit
		}
	}
	for pattern, limit := range cfg.MaxLinesByGlob {
		if limit <= 0 {
			continue
		}
		if matched, err := matchHygieneGlob(rel, pattern); err == nil && matched && (cap == 0 || limit < cap) {
			cap = limit
		}
	}
	if cap > 0 {
		return cap, true
	}
	return cfg.MaxSourceLines, false
}

func checkSourceLines(rel, text string, nlines int, isSource bool, ctx BlobContext) []Finding {
	limit, explicit := resolveSourceLineLimit(rel, ctx.Config)
	if !isSource && !explicit {
		return nil
	}
	if nlines > limit {
		if strings.Contains(text, "git:allow-bloat") {
			return nil
		}
		return []Finding{{Tag: "BLOAT", Rel: rel,
			Detail: fmt.Sprintf("%d lines exceeds %d-line limit (split module or add 'git:allow-bloat')", nlines, limit)}}
	}
	if isSource && ctx.SourceWarning != nil && ctx.Config.WarnSourceLines > 0 && nlines > ctx.Config.WarnSourceLines {
		ctx.SourceWarning(rel, fmt.Sprintf("%d lines exceeds %d-line advisory (hard limit %d); consider splitting by responsibility", nlines, ctx.Config.WarnSourceLines, limit))
	}
	return nil
}
