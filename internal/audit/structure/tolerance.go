package structure

import (
	"fmt"
	"sort"
	"strings"
)

// ApplyTolerance absorbs up to allowed_* findings per class and reports counts.
func ApplyTolerance(failures []string, cfg Config) ([]string, map[string][2]int) {
	seen := make(map[string]int)
	absorbed := make(map[string]int)
	kept := make([]string, 0)
	for _, message := range failures {
		tag := message
		if index := strings.IndexByte(message, ' '); index >= 0 {
			tag = message[:index]
		}
		limit := 0
		if key, known := TagKeys[tag]; known {
			limit = cfg.Values[key]
		}
		seen[tag]++
		if limit != 0 && seen[tag] <= limit {
			absorbed[tag]++
			continue
		}
		kept = append(kept, message)
	}
	report := make(map[string][2]int, len(absorbed))
	tags := make([]string, 0, len(absorbed))
	for tag := range absorbed {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	for _, tag := range tags {
		report[tag] = [2]int{absorbed[tag], seen[tag]}
	}
	return kept, report
}

func CountBaselineClasses(findings []Finding) map[string]int {
	counts := make(map[string]int, len(RatchetKeys))
	for _, key := range RatchetKeys {
		counts[key] = 0
	}
	for _, finding := range findings {
		if key, ok := TagKeys[finding.Tag]; ok {
			counts[key]++
		}
	}
	return counts
}

func FormatSkipped(skipped []string) string {
	limit := len(skipped)
	if limit > 5 {
		limit = 5
	}
	parts := make([]string, 0, limit)
	for _, item := range skipped[:limit] {
		parts = append(parts, quotePython(item))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func quotePython(value string) string {
	var builder strings.Builder
	builder.WriteByte('\'')
	for _, r := range value {
		switch r {
		case '\\':
			builder.WriteString(`\\`)
		case '\'':
			builder.WriteString(`\'`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		default:
			builder.WriteRune(r)
		}
	}
	builder.WriteByte('\'')
	return builder.String()
}

func ToleranceTail(report map[string][2]int) string {
	if len(report) == 0 {
		return ""
	}
	tags := make([]string, 0, len(report))
	for tag := range report {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	parts := make([]string, 0, len(tags))
	for _, tag := range tags {
		counts := report[tag]
		parts = append(parts, fmt.Sprintf("%s %d/%d", tag, counts[0], counts[1]))
	}
	return " (baseline tolerated: " + strings.Join(parts, ", ") + ")"
}
