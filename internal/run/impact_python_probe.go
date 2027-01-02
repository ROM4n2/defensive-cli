package run

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/engine"
	"github.com/ROM4n2/defensive-cli/v5/internal/gate"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/process"
	"github.com/ROM4n2/defensive-cli/v5/internal/reuse"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

const (
	maxPythonSourceFileBytes  = 512 * 1024
	maxPythonTotalSourceBytes = 8 * 1024 * 1024
	pythonVersionTimeout      = 5 * time.Second
	pythonReportTempPattern   = "dfs-pytest-report-*.xml"
)

var pythonLockfiles = []string{
	"uv.lock",
	"poetry.lock",
	"Pipfile.lock",
}

var pythonIgnoredDirs = map[string]bool{
	".venv":         true,
	"venv":          true,
	"node_modules":  true,
	"__pycache__":   true,
	".git":          true,
	".pytest_cache": true,
	".mypy_cache":   true,
	".ruff_cache":   true,
	"site-packages": true,
}

func resolvePythonImpactAdapter(root string, cfg config.Config) (bool, string) {
	facts, err := config.InspectRoot(root)
	switch cfg.Impact.Adapter {
	case "", "auto":
		if err != nil {
			return false, "cannot inspect repository layout"
		}
		if len(facts.Projects) > 1 {
			return false, "mixed repository requires full suite"
		}
		if len(facts.Projects) == 1 && facts.Projects[0].Engine == "Python" && facts.Projects[0].Runner == "pytest" {
			return true, ""
		}
		return false, ""
	case "pytest":
		if err == nil {
			for _, p := range facts.Projects {
				if p.Engine == "Python" {
					return true, ""
				}
			}
		}
		for _, marker := range []string{"pyproject.toml", "pytest.ini", "setup.cfg", "setup.py", "tox.ini"} {
			if isRegularFile(root, marker) {
				return true, ""
			}
		}
		return false, `configured adapter "pytest" requires Python project metadata`
	default:
		return false, "adapter is not pytest"
	}
}

func isIgnoredPythonPath(rel string) bool {
	for _, seg := range strings.Split(rel, "/") {
		if pythonIgnoredDirs[seg] {
			return true
		}
	}
	return false
}

func readPythonSources(root string, blobs map[string]string) (map[string][]byte, string, bool) {
	sources := make(map[string][]byte)
	var total int64
	for rel := range blobs {
		if !strings.HasSuffix(rel, ".py") || isIgnoredPythonPath(rel) {
			continue
		}
		full := filepath.Join(root, filepath.FromSlash(rel))
		info, err := os.Lstat(full)
		if err != nil || !info.Mode().IsRegular() {
			return nil, "unreadable python source: " + rel, false
		}
		if info.Size() > maxPythonSourceFileBytes {
			return nil, "python source exceeds 512 KiB scan cap: " + rel, false
		}
		total += info.Size()
		if total > maxPythonTotalSourceBytes {
			return nil, "python sources exceed 8 MiB scan cap", false
		}
		body, err := os.ReadFile(full)
		if err != nil {
			return nil, "failed to read python source: " + rel, false
		}
		sources[rel] = body
	}
	if len(sources) == 0 {
		return nil, "no python source files found", false
	}
	return sources, "", true
}

func pythonVersionArgv(command []string) ([]string, []string) {
	if len(command) == 0 {
		return nil, nil
	}
	head := strings.ToLower(path.Base(filepath.ToSlash(command[0])))
	for _, ext := range []string{".exe", ".cmd", ".bat"} {
		head = strings.TrimSuffix(head, ext)
	}
	if strings.HasPrefix(head, "python") && len(command) >= 3 && command[1] == "-m" {
		return []string{command[0], "--version"}, []string{command[0], "-m", command[2], "--version"}
	}
	return nil, []string{command[0], "--version"}
}

func probePythonAndPytestVersions(ctx context.Context, root string, command []string, baseEnv []string, deadline time.Time) (string, string, bool) {
	pyArgv, ptArgv := pythonVersionArgv(command)
	if len(ptArgv) == 0 {
		return "", "", false
	}
	runProbe := func(argv []string) (string, bool) {
		timeout := pythonVersionTimeout
		if !deadline.IsZero() {
			rem := time.Until(deadline)
			if rem <= 0 {
				return "", false
			}
			if rem < timeout {
				timeout = rem
			}
		}
		proc, err := process.Run(ctx, process.Request{
			Argv: argv, Dir: root, Env: engine.SpawnEnv(root, command, baseEnv), Timeout: timeout,
		})
		if err != nil || proc.Outcome != process.OutcomeCompleted || proc.ExitCode != 0 || proc.CleanupError != nil {
			return "", false
		}
		return strings.TrimSpace(resultOutput(proc)), true
	}
	ptVer, ok := runProbe(ptArgv)
	if !ok || ptVer == "" {
		return "", "", false
	}
	pyVer := ""
	if len(pyArgv) > 0 {
		if v, vOK := runProbe(pyArgv); vOK {
			pyVer = v
		}
	}
	return pyVer, ptVer, true
}

func pythonImpactFingerprintWithBlobs(ctx context.Context, root string, blobs map[string]string, cfg config.Config, command []string, deadline time.Time) (string, reuse.FingerprintParts, bool) {
	if blobs == nil {
		return "", reuse.FingerprintParts{}, false
	}
	pyVer, ptVer, ok := probePythonAndPytestVersions(ctx, root, command, effectiveTestBaseEnv(cfg, os.Environ()), deadline)
	if !ok {
		return "", reuse.FingerprintParts{}, false
	}
	tools := reuse.PythonToolInputs{
		PythonVersion: pyVer,
		PytestVersion: ptVer,
		ConfigBlobs:   make(map[string]string),
	}
	lockSet := make(map[string]bool, len(pythonLockfiles))
	for _, lf := range pythonLockfiles {
		if h, exists := blobs[lf]; exists {
			if tools.LockfileName == "" {
				tools.LockfileName = lf
				tools.LockfileHash = h
				lockSet[lf] = true
			} else {
				tools.ConfigBlobs[lf] = h
			}
		}
	}
	compiled := make([]*regexp.Regexp, 0, len(testplan.PythonSharedPaths))
	for _, pat := range testplan.PythonSharedPaths {
		if re, err := regexp.Compile("^" + gate.GlobToRegex(pat) + "$"); err == nil {
			compiled = append(compiled, re)
		}
	}
	for rel, h := range blobs {
		if lockSet[rel] {
			continue
		}
		for _, re := range compiled {
			if re.MatchString(rel) {
				tools.ConfigBlobs[rel] = h
				break
			}
		}
	}
	fp, parts := reuse.PythonFingerprintWithOptions(command, tools, os.Environ(), envPolicyOptions(cfg))
	return fp, parts, fp != ""
}

func pythonImpactFingerprint(ctx context.Context, root, initialTree string, cfg config.Config, command []string, deadline time.Time) (string, reuse.FingerprintParts, bool) {
	blobs, ok := git.TreeBlobHashes(root, initialTree)
	if !ok {
		return "", reuse.FingerprintParts{}, false
	}
	return pythonImpactFingerprintWithBlobs(ctx, root, blobs, cfg, command, deadline)
}

func pythonSnapshotToBaseline(tree, fingerprint string, fpParts reuse.FingerprintParts, verifiedAt string, snap testplan.PythonGraphSnapshot) storage.ImpactBaselineRecord {
	nodes := make(map[string]storage.BaselinePythonNode, len(snap.Nodes))
	for k, n := range snap.Nodes {
		nodes[k] = storage.BaselinePythonNode{
			Path:           n.Path,
			Module:         n.Module,
			IsPackage:      n.IsPackage,
			IsTest:         n.IsTest,
			IsConftest:     n.IsConftest,
			Imports:        append([]string(nil), n.Imports...),
			DynamicRisks:   append([]string(nil), n.DynamicRisks...),
			SubprocessRisk: n.SubprocessRisk,
		}
	}
	return storage.ImpactBaselineRecord{
		Schema:           storage.ImpactBaselineSchema,
		Adapter:          "pytest",
		Tree:             tree,
		Fingerprint:      fingerprint,
		FingerprintParts: reuseToStorageFingerprintParts(fpParts),
		VerifiedAt:       verifiedAt,
		PythonNodes:      nodes,
		TotalTestable:    snap.TotalTestable,
		TestFiles:        append([]string(nil), snap.TestFiles...),
	}
}

func baselineToPythonSnapshot(rec storage.ImpactBaselineRecord) testplan.PythonGraphSnapshot {
	nodes := make(map[string]testplan.PythonGraphNode, len(rec.PythonNodes))
	for k, n := range rec.PythonNodes {
		nodes[k] = testplan.PythonGraphNode{
			Path:           n.Path,
			Module:         n.Module,
			IsPackage:      n.IsPackage,
			IsTest:         n.IsTest,
			IsConftest:     n.IsConftest,
			Imports:        append([]string(nil), n.Imports...),
			DynamicRisks:   append([]string(nil), n.DynamicRisks...),
			SubprocessRisk: n.SubprocessRisk,
		}
	}
	return testplan.PythonGraphSnapshot{
		Nodes:         nodes,
		TestFiles:     append([]string(nil), rec.TestFiles...),
		TotalTestable: rec.TotalTestable,
	}
}

// collectPythonUnitBlobs returns the git blob hashes for unitID, every
// ancestor conftest.py file, and the transitive internal Python imports of both.
func collectPythonUnitBlobs(unitID string, snap testplan.PythonGraphSnapshot, blobs map[string]string) map[string]string {
	modToFiles := make(map[string][]string, len(snap.Nodes))
	for file, node := range snap.Nodes {
		if node.Module != "" {
			modToFiles[node.Module] = append(modToFiles[node.Module], file)
		}
	}
	queue := []string{unitID}
	// Seed ancestor conftest.py files BEFORE BFS so their transitive imports
	// are hashed into UnitProof (Red Card #1).
	dir := path.Dir(unitID)
	for {
		conf := "conftest.py"
		if dir != "." && dir != "" {
			conf = dir + "/conftest.py"
		}
		if _, exists := snap.Nodes[conf]; exists {
			queue = append(queue, conf)
		} else if _, exists := blobs[conf]; exists {
			queue = append(queue, conf)
		}
		if dir == "." || dir == "" {
			break
		}
		parent := path.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	visited := make(map[string]bool)
	for i := 0; i < len(queue); i++ {
		file := queue[i]
		if visited[file] {
			continue
		}
		visited[file] = true
		node, ok := snap.Nodes[file]
		if !ok {
			continue
		}
		for _, depMod := range node.Imports {
			for _, depFile := range modToFiles[depMod] {
				if !visited[depFile] {
					queue = append(queue, depFile)
				}
			}
		}
	}
	files := make(map[string]string, len(visited))
	for file := range visited {
		if h, ok := blobs[file]; ok {
			files[file] = h
		}
	}
	return files
}

func pythonUnitHash(unit testplan.SelectedUnit, command []string, tree string, snap testplan.PythonGraphSnapshot, blobs map[string]string) string {
	argv := append(append([]string(nil), command...), unit.ID)
	if unit.TreeBoundCache {
		return reuse.ComputeTreeBoundUnitHash(unit.ID, argv, tree)
	}
	return reuse.ComputeUnitHash(unit.ID, argv, collectPythonUnitBlobs(unit.ID, snap, blobs))
}

func matchPythonFileEvidence(root string, ev engine.PythonJUnitEvidence, unitID string) (engine.PythonFileEvidence, bool) {
	var agg engine.PythonFileEvidence
	matched := false
	merge := func(f engine.PythonFileEvidence) {
		if !matched {
			agg = engine.PythonFileEvidence{Key: unitID, OK: true}
			matched = true
		}
		agg.Passed += f.Passed
		agg.Failed += f.Failed
		agg.Skipped += f.Skipped
		if !f.OK {
			agg.OK = false
		}
	}
	for fileKey, f := range ev.Files {
		if fileKey == unitID {
			merge(f)
			continue
		}
		if norm, ok := normalizeNodeReportPath(root, fileKey); ok && norm == unitID {
			merge(f)
		}
	}
	if matched {
		return agg, true
	}
	// Fallback: match by dotted module name against JUnit classname.
	mod := strings.TrimSuffix(unitID, ".py")
	mod = strings.ReplaceAll(mod, "/", ".")
	if f, ok := ev.Classes[mod]; ok {
		merge(f)
	}
	prefix := mod + "."
	for cls, f := range ev.Classes {
		if strings.HasPrefix(cls, prefix) {
			merge(f)
		}
	}
	return agg, matched
}

func failedPythonUnitsFromReport(root, reportPath string, fallback []string) []string {
	raw, ok := readBoundedReport(reportPath)
	if !ok {
		return fallback
	}
	ev, parseOK := engine.ParsePytestJUnitXML(raw)
	if !parseOK {
		return fallback
	}
	failedSet := make(map[string]bool)
	for _, id := range fallback {
		f, exists := matchPythonFileEvidence(root, ev, id)
		// Retain missing, crashed, failed, and zero-passed (skipped-only) units (#103/#104).
		if !exists || !f.OK || f.Failed > 0 || f.Passed <= 0 {
			failedSet[id] = true
		}
	}
	for fileKey, f := range ev.Files {
		if !f.OK || f.Failed > 0 {
			if norm, normOK := normalizeNodeReportPath(root, fileKey); normOK {
				failedSet[norm] = true
			} else if strings.TrimSpace(fileKey) != "" {
				failedSet[fileKey] = true
			}
		}
	}
	if len(failedSet) == 0 {
		return fallback
	}
	failed := make([]string, 0, len(failedSet))
	for id := range failedSet {
		failed = append(failed, id)
	}
	sort.Strings(failed)
	return failed
}
