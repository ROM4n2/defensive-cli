package check

import (
	"fmt"
	"github.com/ROM4n2/defensive-cli/v5/internal/audit/hygiene"
	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"os"
	"path/filepath"
	"strings"
)

func loadHygieneConfig(root string, gateHygiene config.GateHygieneConfig) (hygiene.Config, error) {
	path := filepath.Join(root, filepath.FromSlash(hygiene.ConfigRel))
	info, err := os.Stat(path)
	var cfg hygiene.Config
	if err != nil || !info.Mode().IsRegular() {
		cfg = hygiene.DefaultConfig()
	} else {
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return hygiene.Config{}, fmt.Errorf("cannot read %s: %v", hygiene.ConfigRel, readErr)
		}
		parsed, parseErr := hygiene.ParseConfig(data)
		if parseErr != nil {
			return hygiene.Config{}, parseErr
		}
		cfg = parsed
	}
	if len(gateHygiene.ForbidFilenames) > 0 {
		cfg.ForbidFilenames = append([]string(nil), gateHygiene.ForbidFilenames...)
	}
	if len(gateHygiene.MaxLinesByGlob) > 0 {
		merged := make(map[string]int, len(gateHygiene.MaxLinesByGlob))
		for pattern, limit := range gateHygiene.MaxLinesByGlob {
			merged[pattern] = limit
		}
		cfg.MaxLinesByGlob = merged
	}
	return cfg, nil
}

func loadModuleBudgets(root string) (map[string]int, error) {
	path := filepath.Join(root, filepath.FromSlash(hygiene.ModuleBudgetsRel))
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return map[string]int{}, nil
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		return nil, fmt.Errorf("%s is not valid JSON: %v", hygiene.ModuleBudgetsRel, readErr)
	}
	return hygiene.ParseModuleBudgets(data)
}

func readAttributeLines(root string) []string {
	lines := make([]string, 0)
	candidates := []string{filepath.Join(root, ".gitattributes")}
	if attrsPath, ok := git.GitPath(root, "info/attributes"); ok {
		candidates = append(candidates, attrsPath)
	} else {
		candidates = append(candidates, filepath.Join(root, ".git", "info", "attributes"))
	}
	for _, path := range candidates {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			continue
		}
		lines = append(lines, hygiene.Lines(string(data))...)
	}
	return lines
}

func gitattributesPinFindings(root string, cfg hygiene.Config) []hygiene.Finding {
	if !cfg.RequireEOLPin {
		return nil
	}
	usesGithooks := false
	if info, err := os.Stat(filepath.Join(root, ".githooks")); err == nil && info.IsDir() {
		usesGithooks = true
	} else if strings.Contains(git.ConfigGet(root, "core.hooksPath"), ".githooks") {
		usesGithooks = true
	}
	if !usesGithooks {
		return nil
	}
	return hygiene.CheckGitattributesPins(true, readAttributeLines(root), cfg.RequireEOLPin)
}

type stagedSnapshot struct {
	loaded  bool
	pathsOK bool
	paths   []string
	blobsOK bool
	blobs   map[string][]byte
}

func (s *stagedSnapshot) load(root string) {
	if s.loaded {
		return
	}
	s.loaded = true
	paths, ok := git.StagedPaths(root)
	if !ok {
		return
	}
	s.pathsOK = true
	s.paths = paths
	if len(paths) == 0 {
		s.blobsOK = true
		s.blobs = map[string][]byte{}
		return
	}
	blobs, blobOK := git.CatFileBatch(root, paths)
	if !blobOK {
		return
	}
	s.blobsOK = true
	s.blobs = blobs
}

func collectHygiene(root string, gateHygiene config.GateHygieneConfig, staged bool, warn func(rel, detail string)) (hygiene.Config, []hygiene.Finding, int, error) {
	return collectHygieneWithSnapshot(root, gateHygiene, staged, nil, warn)
}

func collectHygieneWithSnapshot(root string, gateHygiene config.GateHygieneConfig, staged bool, snap *stagedSnapshot, warn func(rel, detail string)) (hygiene.Config, []hygiene.Finding, int, error) {
	cfg, err := loadHygieneConfig(root, gateHygiene)
	if err != nil {
		return hygiene.Config{}, nil, 0, err
	}
	moduleBudgets, err := loadModuleBudgets(root)
	if err != nil {
		return hygiene.Config{}, nil, 0, err
	}
	findings := gitattributesPinFindings(root, cfg)

	var paths []string
	var stagedBlobs map[string][]byte
	if staged {
		if snap == nil {
			var local stagedSnapshot
			snap = &local
		}
		snap.load(root)
		if !snap.pathsOK {
			return hygiene.Config{}, nil, 0, fmt.Errorf(
				"`git diff --cached --name-only -z --diff-filter=ACMR` failed in %s (git unavailable or not a repository)", root,
			)
		}
		paths = snap.paths
		if len(paths) > 0 {
			if !snap.blobsOK {
				return hygiene.Config{}, nil, 0, fmt.Errorf("git cat-file exited 1")
			}
			stagedBlobs = snap.blobs
		}
	} else {
		values, ok := git.TrackedPaths(root)
		if !ok {
			return hygiene.Config{}, nil, 0, fmt.Errorf("`git ls-files -z` failed in %s (git unavailable or not a repository)", root)
		}
		paths = values
	}

	for _, rel := range paths {
		diskPath := filepath.Join(root, filepath.FromSlash(rel))
		var data []byte
		brokenSymlink := false
		if staged {
			blob, ok := stagedBlobs[rel]
			if !ok {
				continue
			}
			data = blob
			brokenSymlink = isBrokenSymlink(diskPath)
		} else {
			lstat, lstatErr := os.Lstat(diskPath)
			if lstatErr != nil {
				continue
			}
			isSymlink := lstat.Mode()&os.ModeSymlink != 0
			_, statErr := os.Stat(diskPath)
			targetExists := statErr == nil
			if isSymlink && !targetExists {
				brokenSymlink = true
				data = []byte{}
			} else {
				if !isSymlink && !lstat.Mode().IsRegular() {
					continue
				}
				body, readErr := os.ReadFile(diskPath)
				if readErr != nil {
					return hygiene.Config{}, nil, 0, fmt.Errorf("cannot read %s: %v", rel, readErr)
				}
				data = body
			}
		}
		findings = append(findings, hygiene.CheckBlob(rel, data, hygiene.BlobContext{
			Config: cfg, ModuleBudgets: moduleBudgets, BrokenSymlink: brokenSymlink,
			PythonSyntax: pythonSyntaxCheck, SourceWarning: warn,
		})...)
	}

	existingFiles := make(map[string]bool, len(moduleBudgets))
	for rel := range moduleBudgets {
		info, statErr := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
		existingFiles[rel] = statErr == nil && info.Mode().IsRegular()
	}
	findings = append(findings, hygiene.StaleModuleBudgets(paths, moduleBudgets, existingFiles)...)
	return cfg, findings, len(paths), nil
}

func isBrokenSymlink(path string) bool {
	lstat, err := os.Lstat(path)
	if err != nil || lstat.Mode()&os.ModeSymlink == 0 {
		return false
	}
	_, statErr := os.Stat(path)
	return statErr != nil
}

func runHygieneAudit(root string, gateHygiene config.GateHygieneConfig, staged bool) ([]Event, bool, error) {
	return runHygieneAuditWithSnapshot(root, gateHygiene, staged, nil)
}

func runHygieneAuditWithSnapshot(root string, gateHygiene config.GateHygieneConfig, staged bool, snap *stagedSnapshot) ([]Event, bool, error) {
	warnings := sourceWarnings{}
	if !staged {
		if entries, ok := git.StatusEntries(root); ok {
			changedSet := make(map[string]bool, len(entries))
			for _, entry := range entries {
				changedSet[filepath.ToSlash(entry.Rel)] = true
			}
			warnings.changedOnly = true
			warnings.changedSet = changedSet
		}
	}
	cfg, findings, pathCount, err := collectHygieneWithSnapshot(root, gateHygiene, staged, snap, warnings.add)
	if err != nil {
		return nil, false, err
	}
	kept, suppressed := hygiene.ApplyBaselineTolerance(findings, cfg.Ratchet)
	tail := hygiene.SuppressionTail(suppressed)
	scope := "tracked"
	if staged {
		scope = "staged"
	}
	if len(kept) > 0 {
		events := []Event{{Kind: EventBlock, Text: fmt.Sprintf("hygiene: %d issue(s) in %s file(s)%s", len(kept), scope, tail)}}
		for _, finding := range kept {
			events = append(events, Event{Kind: EventFinding, Text: finding.String()})
		}
		return append(events, warnings.events()...), true, nil
	}
	events := []Event{{Kind: EventPass, Text: fmt.Sprintf(
		"hygiene: %d %s file(s) (size/lines/paths/conflicts/AST).%s", pathCount, scope, tail,
	)}}
	return append(events, warnings.events()...), false, nil
}

func runHygieneRatchetGuard(root string) ([]Event, bool, error) {
	data, ok := git.ShowFile(root, "HEAD:"+hygiene.ConfigRel)
	if !ok {
		return nil, false, fmt.Errorf("ratchet-guard: %s not present at HEAD; commit a baseline first", hygiene.ConfigRel)
	}
	committed, err := hygiene.ParseCommittedRatchet(data)
	if err != nil {
		return nil, false, err
	}
	cfg, err := loadHygieneConfig(root, config.GateHygieneConfig{})
	if err != nil {
		return nil, false, err
	}
	raised := hygiene.CompareRatchet(committed, cfg)
	if len(raised) > 0 {
		events := []Event{{Kind: EventBlock, Text: "hygiene ratchet violated — bucket allowances may only decrease:"}}
		for _, item := range raised {
			events = append(events, Event{Kind: EventFinding, Text: item})
		}
		return events, true, nil
	}
	return []Event{{Kind: EventPass, Text: fmt.Sprintf(
		"hygiene ratchet intact (%d buckets, no tolerance increase vs HEAD)", len(cfg.Ratchet),
	)}}, false, nil
}

func emitHygieneBaseline(root string, gateHygiene config.GateHygieneConfig) Result {
	cfg, findings, _, err := collectHygiene(root, gateHygiene, false, nil)
	if err != nil {
		return resultWithEvents(1, errorEvents(err.Error(), fixInputAction))
	}
	buckets := hygiene.CountBaselineBuckets(findings)
	commit := git.HeadShortSHA(root)
	payload, err := hygiene.BuildBaselinePayload(cfg.Existing, buckets, commit)
	if err != nil {
		return resultWithEvents(1, errorEvents(fmt.Sprintf("cannot encode %s: %v", hygiene.ConfigRel, err), fixInputAction))
	}
	path := filepath.Join(root, filepath.FromSlash(hygiene.ConfigRel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return resultWithEvents(1, errorEvents(fmt.Sprintf("cannot create data directory: %v", err), fixInputAction))
	}
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		return resultWithEvents(1, errorEvents(fmt.Sprintf("cannot write %s: %v", hygiene.ConfigRel, err), fixInputAction))
	}
	events := []Event{{Kind: EventBaseline, Text: fmt.Sprintf("wrote %s at commit %s:", hygiene.ConfigRel, commit)}}
	for _, key := range hygiene.SortedBucketKeys(buckets) {
		events = append(events, Event{Kind: EventIndented, Text: fmt.Sprintf("%s = %d", key, buckets[key])})
	}
	return resultWithEvents(0, events)
}
