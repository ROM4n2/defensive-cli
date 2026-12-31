package run

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func isLanguageMatch(engineName, rel string) bool {
	norm := strings.ToLower(filepath.ToSlash(strings.TrimSpace(rel)))
	base := filepath.Base(norm)
	ext := filepath.Ext(base)
	switch engineName {
	case "go":
		return ext == ".go" || base == "go.mod" || base == "go.sum" || base == "go.work" || base == "go.work.sum"
	case "pytest":
		return ext == ".py" || ext == ".pyi" ||
			base == "pyproject.toml" || base == "pytest.ini" ||
			base == "setup.cfg" || base == "setup.py" ||
			base == "tox.ini" || base == "conftest.py"
	case "node":
		switch ext {
		case ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts":
			return true
		}
		return base == "package.json" || base == "tsconfig.json" ||
			strings.HasPrefix(base, "vitest.config.") || strings.HasPrefix(base, "jest.config.")
	default:
		return true
	}
}

func summarizeExtensions(changes []testplan.Change) string {
	seen := map[string]bool{}
	for _, ch := range changes {
		base := filepath.Base(strings.ToLower(filepath.ToSlash(ch.Rel)))
		ext := filepath.Ext(base)
		if ext == "" {
			ext = base
		}
		seen[ext] = true
	}
	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) > 4 {
		keys = append(keys[:4], "...")
	}
	return strings.Join(keys, ",")
}

var ignorableUntrackedSuffixes = []string{
	".db", ".db-wal", ".db-shm", ".db-journal",
	".sqlite", ".sqlite3", ".sqlite-wal", ".sqlite-shm", ".sqlite3-wal", ".sqlite3-shm",
	".log", ".tmp", ".temp", ".bak", ".swp", ".swo", ".cache", ".pid", ".pyc", ".pyo",
}

func isIgnorableUntrackedArtifact(ch testplan.Change) bool {
	if strings.TrimSpace(ch.Code) != "??" {
		return false
	}
	norm := strings.ToLower(filepath.ToSlash(strings.TrimSpace(ch.Rel)))
	if norm == ".dfs" || strings.HasPrefix(norm, ".dfs/") {
		return true
	}
	base := filepath.Base(norm)
	if base == ".ds_store" || base == "thumbs.db" {
		return true
	}
	for _, suffix := range ignorableUntrackedSuffixes {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	return false
}

// checkUnmatchedDiffRunner detects bare full runs where changed files have zero
// overlap with the executed runner's language inputs (e.g., .kt-only edits in a
// polyglot repo without .dfs.toml running Go tests). It logs a bounded warn
// event and returns a concise one-line guidance note without skipping tests.
func checkUnmatchedDiffRunner(root, version, engineName string, changes []testplan.Change) string {
	if len(changes) == 0 {
		return ""
	}
	switch engineName {
	case "go", "pytest", "node":
	default:
		return ""
	}
	relevant := make([]testplan.Change, 0, len(changes))
	for _, ch := range changes {
		if isIgnorableUntrackedArtifact(ch) {
			continue
		}
		relevant = append(relevant, ch)
	}
	if len(relevant) == 0 {
		return ""
	}
	for _, ch := range relevant {
		if isLanguageMatch(engineName, ch.Rel) {
			return ""
		}
	}
	exts := summarizeExtensions(relevant)
	recordRunEventForRootWithSeverity(
		root, storage.CLIEventSeverityWarn, storage.CLIEventUnmatchedDiffRunner, version,
		fmt.Sprintf("runner=%s ran for %d changed file(s) with extensions [%s]", engineName, len(relevant), exts),
	)
	return fmt.Sprintf("no %s files changed; only runner=%s ran (run `dfs-cli inspect --toml` or configure [tests.impact]/[tests.scopes])", engineName, engineName)
}

func recordOutputSNRFallback(root, version, engineName, combined string) {
	if engineName == "go" && strings.Contains(combined, "Go event output withheld") {
		recordRunEventForRootWithSeverity(
			root, storage.CLIEventSeverityWarn, storage.CLIEventOutputSNRFallback, version,
			"go test -json display fell back to withheld output",
		)
	}
}
