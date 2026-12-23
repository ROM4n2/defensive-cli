package check

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ROM4n2/defensive-cli/go/internal/audit/hygiene"
	"github.com/ROM4n2/defensive-cli/go/internal/audit/structure"
	"github.com/ROM4n2/defensive-cli/go/internal/git"
)

func loadStructureConfig(root string) (structure.Config, error) {
	path := filepath.Join(root, filepath.FromSlash(structure.ConfigRel))
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return structure.DefaultConfig(), nil
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		return structure.Config{}, fmt.Errorf("cannot read %s: %v", structure.ConfigRel, readErr)
	}
	if !utf8.Valid(data) {
		return structure.Config{}, fmt.Errorf("cannot read %s: invalid UTF-8", structure.ConfigRel)
	}
	return structure.ParseConfig(data)
}

func isolatedDFSDir(root string) bool {
	info, err := os.Stat(filepath.Join(root, ".dfs"))
	if err != nil || !info.IsDir() {
		return false
	}
	if !git.IsIgnored(root, ".dfs/") {
		return false
	}
	tracked, ok := git.LsFilesZ(root, ".dfs")
	return ok && len(tracked) == 0
}

func pythonModulesInTree(root string) []string {
	pruneDFS := isolatedDFSDir(root)
	modules := make([]string, 0)
	var walk func(dir, prefix string)
	walk = func(dir, prefix string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			name := entry.Name()
			rel := name
			if prefix != "" {
				rel = prefix + "/" + name
			}
			if entry.IsDir() {
				if prefix == "" && name == ".dfs" && pruneDFS {
					continue
				}
				if structure.SkipDir(name) {
					continue
				}
				walk(filepath.Join(dir, name), rel)
				continue
			}
			if !strings.HasSuffix(name, ".py") || !structure.IsPythonPath(rel) {
				continue
			}
			modules = append(modules, rel)
		}
	}
	walk(root, "")
	sort.Strings(modules)
	return modules
}

func pythonSyntaxCheck(_ string, text string) *hygiene.SyntaxIssue {
	if _, problem := structure.ParseSource([]byte(text)); problem != nil {
		return &hygiene.SyntaxIssue{Line: problem.Line, Message: problem.Message}
	}
	return nil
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

func readPythonSources(root string) (map[string]string, []string) {
	modules := pythonModulesInTree(root)
	sources := make(map[string]string, len(modules))
	unreadable := make([]string, 0)
	for _, rel := range modules {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			unreadable = append(unreadable, fmt.Sprintf("%s: %v", rel, err))
			continue
		}
		sources[rel] = decodeUTF8Replace(data)
	}
	return sources, unreadable
}

func runStructureAudit(root string) ([]Event, bool, error) {
	cfg, err := loadStructureConfig(root)
	if err != nil {
		return nil, false, err
	}
	sources, unreadable := readPythonSources(root)
	if len(unreadable) > 0 {
		events := []Event{{Kind: EventBlock, Text: fmt.Sprintf(
			"structure: %d module(s) could not be read; cannot verify:", len(unreadable),
		)}}
		for _, item := range unreadable {
			events = append(events, Event{Kind: EventFinding, Text: item})
		}
		events = append(events, Event{Kind: EventNext, Text: "restore read access to the listed modules, then re-run `dfs-cli check --mode ci`."})
		return events, true, nil
	}
	findings, count, skipped := structure.AnalyzeSources(sources, cfg, false)
	if count == 0 {
		return []Event{{Kind: EventSkip, Text: "structure: no Python modules found; native project tools must take over."}}, false, nil
	}
	failures, suppressed := structure.ApplyTolerance(structure.FindStrings(findings), cfg)
	tail := structure.ToleranceTail(suppressed)
	if len(failures) > 0 {
		events := []Event{{Kind: EventBlock, Text: fmt.Sprintf("structure: %d issue(s)%s", len(failures), tail)}}
		for _, message := range failures {
			events = append(events, Event{Kind: EventFinding, Text: message})
		}
		if len(skipped) > 0 {
			events = append(events, Event{Kind: EventDetail, Text: fmt.Sprintf(
				"(%d module(s) skipped for syntax errors: %s)", len(skipped), structure.FormatSkipped(skipped),
			)})
		}
		return events, true, nil
	}
	return []Event{{Kind: EventPass, Text: fmt.Sprintf(
		"structure: %d module(s) (cycles/fanout/functions/nesting/classes/stubs/vacuous-tests).%s",
		count, tail,
	)}}, false, nil
}

func runStructureRatchetGuard(root string) ([]Event, bool, error) {
	data, ok := git.ShowFile(root, "HEAD:"+structure.ConfigRel)
	if !ok {
		return nil, false, fmt.Errorf("ratchet-guard: %s not present at HEAD; commit a baseline first", structure.ConfigRel)
	}
	committed, err := structure.ParseCommittedConfig(data)
	if err != nil {
		return nil, false, err
	}
	current, err := loadStructureConfig(root)
	if err != nil {
		return nil, false, err
	}
	raised := structure.CompareRatchet(committed, current)
	if len(raised) > 0 {
		events := []Event{{Kind: EventBlock, Text: "structure ratchet violated — allowed_* may only decrease:"}}
		for _, item := range raised {
			events = append(events, Event{Kind: EventFinding, Text: item})
		}
		return events, true, nil
	}
	return []Event{{Kind: EventPass, Text: fmt.Sprintf(
		"structure ratchet intact (%d classes, no tolerance increase vs HEAD)", len(structure.RatchetKeys),
	)}}, false, nil
}

func quotePy(value string) string {
	escaped := strings.ReplaceAll(value, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `'`, `\'`)
	return "'" + escaped + "'"
}

type snapshotData struct {
	config    []byte
	hasConfig bool
	sources   map[string]string
}

func readStructureSnapshot(root, sha string) (snapshotData, error) {
	entries, ok := git.LsTree(root, sha)
	if !ok {
		return snapshotData{}, fmt.Errorf("cannot read Git tree %s", sha)
	}
	selected := make([]git.TreeEntry, 0)
	oids := make([]string, 0)
	seenOID := map[string]bool{}
	for _, entry := range entries {
		if entry.Kind != "blob" {
			continue
		}
		if entry.Rel != structure.ConfigRel && !structure.IsPythonPath(entry.Rel) {
			continue
		}
		selected = append(selected, entry)
		if !seenOID[entry.OID] {
			seenOID[entry.OID] = true
			oids = append(oids, entry.OID)
		}
	}
	blobs, ok := git.CatFileBlobs(root, oids)
	if !ok {
		return snapshotData{}, fmt.Errorf("git cat-file failed while reading structure snapshot")
	}
	data := snapshotData{}
	for _, entry := range selected {
		if entry.Rel == structure.ConfigRel {
			if entry.Mode != "100644" && entry.Mode != "100755" {
				return snapshotData{}, fmt.Errorf("%s must be a regular file", structure.ConfigRel)
			}
			blob, present := blobs[entry.OID]
			if !present {
				return snapshotData{}, fmt.Errorf("structure snapshot is missing Git blob %s", entry.OID)
			}
			if !utf8.Valid(blob) {
				return snapshotData{}, fmt.Errorf("cannot decode %s as UTF-8", structure.ConfigRel)
			}
			data.config = blob
			data.hasConfig = true
			continue
		}
		if entry.Mode == "100644" || entry.Mode == "100755" {
			blob, present := blobs[entry.OID]
			if !present {
				return snapshotData{}, fmt.Errorf("structure snapshot is missing Git blob %s", entry.OID)
			}
			if data.sources == nil {
				data.sources = make(map[string]string)
			}
			data.sources[entry.Rel] = decodeUTF8Replace(blob)
		}
	}
	return data, nil
}

func runStructureDelta(root, baseRef string) ([]Event, bool, error) {
	base, ok := git.ResolveCommit(root, baseRef)
	if !ok {
		return nil, false, fmt.Errorf("cannot resolve Git revision %s; fetch the required commit(s)", quotePy(baseRef))
	}
	head, ok := git.ResolveCommit(root, "HEAD")
	if !ok {
		return nil, false, fmt.Errorf("cannot resolve Git revision 'HEAD'; fetch the required commit(s)")
	}
	if !git.IsAncestor(root, base, head) {
		return nil, false, fmt.Errorf("structure base is not an available ancestor of HEAD; fetch history or use the PR merge base")
	}
	before, err := readStructureSnapshot(root, base)
	if err != nil {
		return nil, false, err
	}
	after, err := readStructureSnapshot(root, head)
	if err != nil {
		return nil, false, err
	}
	var basePolicy []byte
	if before.hasConfig {
		basePolicy = before.config
	}
	cfg, err := structure.ParseConfig(basePolicy)
	if err != nil {
		return nil, false, err
	}
	var headPolicy []byte
	if after.hasConfig {
		headPolicy = after.config
	}
	proposed, err := structure.ParseConfig(headPolicy)
	if err != nil {
		return nil, false, err
	}
	oldFindings, _, skippedBase := structure.AnalyzeSources(before.sources, cfg, true)
	currentFindings, count, skippedHead := structure.AnalyzeSources(after.sources, cfg, true)
	if len(skippedBase) > 0 || len(skippedHead) > 0 {
		return nil, false, fmt.Errorf(
			"cannot compare unparsed Python: base=%s, HEAD=%s",
			structure.FormatSkipped(skippedBase), structure.FormatSkipped(skippedHead),
		)
	}
	events := make([]Event, 0)
	if !structure.EqualConfig(proposed, cfg) {
		events = append(events, Event{Kind: EventNotice, Text: "structure policy changed in HEAD; this comparison uses the base policy. Review changes separately."})
	}
	budget := make(map[string]int, len(oldFindings))
	for _, finding := range oldFindings {
		budget[finding.Key()]++
	}
	added := make([]structure.Finding, 0)
	for _, finding := range currentFindings {
		key := finding.Key()
		if budget[key] > 0 {
			budget[key]--
			continue
		}
		added = append(added, finding)
	}
	baseShort := base
	if len(baseShort) > 12 {
		baseShort = baseShort[:12]
	}
	headShort := head
	if len(headShort) > 12 {
		headShort = headShort[:12]
	}
	comparison := baseShort + ".." + headShort
	if len(added) > 0 {
		events = append(events, Event{Kind: EventFail, Text: fmt.Sprintf(
			"structure delta (%s): %d new finding(s)", comparison, len(added),
		)})
		for _, finding := range added {
			events = append(events, Event{Kind: EventFinding, Text: finding.String()})
		}
		return events, true, nil
	}
	events = append(events, Event{Kind: EventPass, Text: fmt.Sprintf(
		"structure delta (%s): %d Python module(s), no new findings", comparison, count,
	)})
	return events, false, nil
}

func emitStructureBaseline(root string) Result {
	cfg, err := loadStructureConfig(root)
	if err != nil {
		return resultWithEvents(1, errorEvents(err.Error(), fixInputAction))
	}
	sources, _ := readPythonSources(root)
	findings, _, _ := structure.AnalyzeSources(sources, structure.DefaultConfig(), false)
	counts := structure.CountBaselineClasses(findings)
	commit := git.HeadShortSHA(root)
	payload, err := structure.BaselinePayload(cfg, counts, commit)
	if err != nil {
		return resultWithEvents(1, errorEvents(fmt.Sprintf("cannot encode %s: %v", structure.ConfigRel, err), fixInputAction))
	}
	path := filepath.Join(root, filepath.FromSlash(structure.ConfigRel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return resultWithEvents(1, errorEvents(fmt.Sprintf("cannot create data directory: %v", err), fixInputAction))
	}
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		return resultWithEvents(1, errorEvents(fmt.Sprintf("cannot write %s: %v", structure.ConfigRel, err), fixInputAction))
	}
	events := []Event{{Kind: EventBaseline, Text: fmt.Sprintf("wrote %s at commit %s:", structure.ConfigRel, commit)}}
	for _, key := range structure.RatchetKeys {
		events = append(events, Event{Kind: EventIndented, Text: key + " = " + strconv.Itoa(counts[key])})
	}
	return resultWithEvents(0, events)
}

