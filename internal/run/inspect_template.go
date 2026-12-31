package run

import (
	"fmt"
	"path"
	"strings"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func buildDeclinedTOMLTemplate(facts config.Inspection, nested []testplan.DiscoveryCandidate, reason string) string {
	var b strings.Builder
	b.WriteString("# dfs-cli .dfs.toml template (review and uncomment before saving)\n")
	if reason != "" {
		b.WriteString("# Auto-inference declined: " + strings.ReplaceAll(reason, "\n", " ") + "\n")
	}
	if len(facts.Projects) > 0 {
		roots := make([]string, 0, len(facts.Projects))
		for _, proj := range facts.Projects {
			roots = append(roots, fmt.Sprintf("%s/%s", proj.Engine, proj.Runner))
		}
		b.WriteString("# Detected root(s): " + strings.Join(roots, ", ") + "\n")
	}
	if len(facts.ForeignMarkers) > 0 {
		b.WriteString("# Detected foreign marker(s): " + strings.Join(facts.ForeignMarkers, ", ") + "\n")
	}
	activeNested := make([]testplan.DiscoveryCandidate, 0, len(nested))
	if len(nested) > 0 {
		labels := make([]string, 0, len(nested))
		seen := make(map[string]bool, len(nested))
		for _, cand := range nested {
			if !cand.RuntimeOnly {
				activeNested = append(activeNested, cand)
			}
			label := fmt.Sprintf("%s (%s)", cand.Path, cand.Engine)
			if cand.RuntimeOnly {
				label = fmt.Sprintf("%s (%s, runtime-only)", cand.Path, cand.Engine)
			}
			if seen[label] {
				continue
			}
			seen[label] = true
			if len(labels) < 32 {
				labels = append(labels, label)
			}
		}
		suffix := ""
		if len(seen) > 32 {
			suffix = fmt.Sprintf(", ... (+%d more)", len(seen)-32)
		}
		b.WriteString("# Detected nested candidate(s): " + strings.Join(labels, ", ") + suffix + "\n")
	}
	b.WriteString("#\n")
	b.WriteString("# [tests]\n")
	b.WriteString("# command = " + templateCommandTOML(facts) + "\n")
	if len(activeNested) > 0 {
		b.WriteString("#\n")
		b.WriteString("# [tests.scopes]\n")
		shown := 0
		seenNames := make(map[string]bool)
		for _, cand := range activeNested {
			if shown >= 4 {
				break
			}
			baseName := scopeRuleName(cand.Path)
			name := baseName
			if seenNames[name] {
				name = baseName + "-" + strings.ToLower(cand.Engine)
			}
			seenNames[name] = true
			b.WriteString("# [[tests.scopes.rules]]\n")
			b.WriteString(fmt.Sprintf("# name = %q\n", name))
			b.WriteString(fmt.Sprintf("# paths = [%q]\n", cand.Path+"/**"))
			if strings.EqualFold(cand.Engine, "go") {
				b.WriteString(fmt.Sprintf("# command = [\"go\", \"-C\", %q, \"test\", \"./...\"]\n", cand.Path))
			} else {
				b.WriteString("# command = [\"<test-command>\", \"...\"]\n")
			}
			shown++
		}
	}
	b.WriteString("#\n")
	b.WriteString("# [tests.impact]\n")
	b.WriteString("# mode = \"auto\" # \"auto\" | \"on\" | \"off\"\n")
	return b.String()
}

func templateCommandTOML(facts config.Inspection) string {
	if len(facts.Projects) == 1 {
		switch strings.ToLower(facts.Projects[0].Engine) {
		case "go":
			return `["go", "test", "./..."]`
		case "python":
			return `["pytest", "-q"]`
		case "node":
			return `["npm", "test"]`
		}
	}
	return `["go", "test", "./..."]`
}

func scopeRuleName(relPath string) string {
	cleaned := strings.Trim(strings.ReplaceAll(relPath, "\\", "/"), "/")
	if cleaned == "" {
		return "subproject"
	}
	name := path.Base(cleaned)
	var out strings.Builder
	for _, r := range name {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-':
			out.WriteRune(r)
		default:
			out.WriteByte('-')
		}
	}
	if out.Len() == 0 {
		return "subproject"
	}
	return out.String()
}
