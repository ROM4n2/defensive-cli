package leak

import (
	"fmt"
	"regexp"
	"strings"
)

type Finding struct {
	Tag    string
	Rel    string
	Line   int
	Detail string
}

func (f Finding) String() string {
	if f.Line > 0 {
		return fmt.Sprintf("[%s] %s:%d: %s", f.Tag, f.Rel, f.Line, f.Detail)
	}
	return fmt.Sprintf("[%s] %s: %s", f.Tag, f.Rel, f.Detail)
}

type StagedInput struct {
	Paths     []string
	Blobs     map[string][]byte
	Pinned    map[string]bool
	DiskCRLF  map[string]bool
	Allowlist Allowlist
	Extra     []*regexp.Regexp
}

func LFScriptCandidates(paths []string) []string {
	candidates := make([]string, 0)
	for _, rel := range paths {
		if strings.HasPrefix(rel, ".githooks/") || strings.HasSuffix(rel, ".sh") || strings.HasSuffix(rel, ".bash") {
			candidates = append(candidates, rel)
		}
	}
	return candidates
}

func LFPinnedScripts(paths []string, attrs map[string]string) map[string]bool {
	pinned := make(map[string]bool)
	candidateSet := make(map[string]bool)
	for _, rel := range LFScriptCandidates(paths) {
		candidateSet[rel] = true
		if strings.HasPrefix(rel, ".githooks/") {
			pinned[rel] = true
		}
	}
	for rel, value := range attrs {
		if !candidateSet[rel] {
			continue
		}
		if value == "lf" {
			pinned[rel] = true
		}
	}
	return pinned
}

func CheckStaged(input StagedInput) []Finding {
	findings := make([]Finding, 0)
	for _, rel := range input.Paths {
		if input.Allowlist.PathExempt(rel) {
			continue
		}
		findings = append(findings, scanOneStaged(rel, input.Blobs[rel], input)...)
	}
	return findings
}

func scanOneStaged(rel string, blob []byte, input StagedInput) []Finding {
	if IsPrivatePath(rel) {
		return []Finding{{Tag: "PRIVATE", Rel: rel, Detail: "private runtime/vault path must not be committed"}}
	}
	findings := make([]Finding, 0)
	if IsSensitiveFilename(rel) {
		findings = append(findings, Finding{Tag: "NAME", Rel: rel, Detail: "sensitive credential or key file"})
	}
	if input.Pinned[rel] && input.DiskCRLF[rel] {
		findings = append(findings, Finding{Tag: "EOL", Rel: rel, Detail: "CRLF in executable hook/script (must be LF)"})
	}
	if magic := detectMagicHeaderRaw(rel, blob); magic != "" {
		findings = append(findings, Finding{Tag: "MAGIC", Rel: rel, Detail: magic})
		return findings
	}
	if containsNulPrefix(blob) {
		return findings
	}
	text := decodeUTF8Replace(blob)
	for index, line := range splitLines(text) {
		if tag, label, ok := scanTextLine(line, input.Allowlist, input.Extra); ok {
			findings = append(findings, Finding{Tag: tag, Rel: rel, Line: index + 1, Detail: label})
		}
	}
	return findings
}

type TreeInput struct {
	Paths     []string
	Contents  map[string][]byte
	Allowlist Allowlist
	Extra     []*regexp.Regexp
}

func CheckTree(input TreeInput) []Finding {
	findings := make([]Finding, 0)
	for _, rel := range input.Paths {
		if input.Allowlist.PathExempt(rel) {
			continue
		}
		if IsPrivatePath(rel) {
			findings = append(findings, Finding{Tag: "PRIVATE", Rel: rel, Detail: "private runtime/vault path must not be tracked"})
			continue
		}
		if IsSensitiveFilename(rel) {
			findings = append(findings, Finding{Tag: "NAME", Rel: rel, Detail: "sensitive credential or key file"})
		}
		blob, ok := input.Contents[rel]
		if !ok {
			continue
		}
		if magic := detectMagicHeaderRaw(rel, blob); magic != "" {
			findings = append(findings, Finding{Tag: "MAGIC", Rel: rel, Detail: magic})
			continue
		}
		if containsNulPrefix(blob) {
			continue
		}
		text := decodeUTF8Replace(blob)
		for index, line := range splitLines(text) {
			if tag, label, ok := scanTextLine(line, input.Allowlist, input.Extra); ok {
				findings = append(findings, Finding{Tag: tag, Rel: rel, Line: index + 1, Detail: label})
			}
		}
	}
	return findings
}
