// Package git owns read-only Git facts: root/git-dir resolution, change entries,
// budget counts, added lines and the throwaway-index worktree tree hash.
package git

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type Entry struct {
	Code string
	Rel  string
}

type AddedLine struct {
	Rel  string
	No   int
	Text string
}

type Error struct {
	Op     string
	Detail string
}

func (e *Error) Error() string {
	if e.Detail == "" {
		return e.Op
	}
	return e.Op + ": " + e.Detail
}

func run(dir string, env []string, args ...string) ([]byte, []byte, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if env != nil {
		cmd.Env = env
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

func text(dir string, args ...string) (string, []byte, error) {
	out, errOut, err := run(dir, nil, args...)
	return string(out), errOut, err
}

func ResolveAbs(path string) string {
	if path == "" {
		return ""
	}
	if resolved, err := filepath.Abs(path); err == nil {
		path = resolved
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	return filepath.Clean(path)
}

func Toplevel(target string) (string, bool) {
	out, _, err := text(target, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", false
	}
	value := strings.TrimSpace(out)
	if value == "" {
		return "", false
	}
	return ResolveAbs(value), true
}

// ResolvePath expands a leading ~ and resolves the path to an absolute clean path.
func ResolvePath(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			if path == "~" {
				path = home
			} else {
				path = filepath.Join(home, path[2:])
			}
		}
	}
	return ResolveAbs(path)
}

// RepoContext holds the Git facts resolved in a single rev-parse invocation.
type RepoContext struct {
	Root       string
	GitDir     string
	InWorkTree bool
	InRepo     bool
}

// ResolveRepoContext resolves the repository root, absolute git dir, and
// worktree membership with a single git rev-parse call, falling back to the
// cleaned candidate path when outside a repository.
func ResolveRepoContext(explicit string) RepoContext {
	candidate := explicit
	if candidate == "" {
		if wd, err := os.Getwd(); err == nil {
			candidate = wd
		}
	}
	if candidate == "" {
		return RepoContext{}
	}
	resolved := ResolvePath(candidate)
	out, _, err := text(resolved, "rev-parse", "--show-toplevel", "--path-format=absolute", "--git-dir", "--is-inside-work-tree")
	if err != nil || len(splitLines(out)) < 3 {
		out, _, err = text(resolved, "rev-parse", "--show-toplevel", "--absolute-git-dir", "--is-inside-work-tree")
	}
	if err != nil {
		return RepoContext{Root: resolved}
	}
	lines := splitLines(out)
	if len(lines) < 3 {
		return RepoContext{Root: resolved}
	}
	top := strings.TrimSpace(lines[0])
	gitDir := strings.TrimSpace(lines[1])
	if top == "" || gitDir == "" {
		return RepoContext{Root: resolved}
	}
	return RepoContext{
		Root:       ResolveAbs(top),
		GitDir:     ResolveAbs(gitDir),
		InWorkTree: strings.TrimSpace(lines[2]) == "true",
		InRepo:     true,
	}
}

// ResolveRoot mirrors resolve_root: explicit -C (or cwd), then the Git toplevel if any.
func ResolveRoot(explicit string) string {
	candidate := explicit
	if candidate == "" {
		if wd, err := os.Getwd(); err == nil {
			candidate = wd
		}
	}
	if candidate == "" {
		return ""
	}
	resolved := ResolvePath(candidate)
	if top, ok := Toplevel(resolved); ok {
		return top
	}
	return resolved
}

func Dir(target string) (string, bool) {
	out, _, err := text(target, "rev-parse", "--path-format=absolute", "--git-dir")
	if err != nil || strings.TrimSpace(out) == "" {
		out, _, err = text(target, "rev-parse", "--absolute-git-dir")
	}
	if err != nil {
		return "", false
	}
	value := strings.TrimSpace(out)
	if value == "" {
		return "", false
	}
	return ResolveAbs(value), true
}

// StatusEntries returns (code, path) for every change vs HEAD including untracked files.
// NUL-delimited output keeps Unicode paths intact; the second token of a rename is the
// old path and is skipped so the reported path matches the old single-line contract.
func StatusEntries(target string) ([]Entry, bool) {
	out, _, err := text(target, "-c", "core.quotePath=false", "status", "--porcelain", "-z", "-uall")
	if err != nil {
		return nil, false
	}
	tokens := strings.Split(out, "\x00")
	entries := make([]Entry, 0, len(tokens))
	for index := 0; index < len(tokens); index++ {
		raw := tokens[index]
		if len(raw) < 4 {
			continue
		}
		code := strings.TrimSpace(raw[:2])
		if code == "" {
			code = raw[:2]
		}
		rel := raw[3:]
		if code[0] == 'R' || code[0] == 'C' {
			index++
		}
		rel = strings.ReplaceAll(rel, "\\", "/")
		rel = strings.Trim(rel, "\"")
		rel = strings.TrimSpace(rel)
		for strings.HasPrefix(rel, "./") {
			rel = rel[2:]
		}
		if rel != "" {
			entries = append(entries, Entry{Code: code, Rel: rel})
		}
	}
	return entries, true
}

// DiffTreePaths returns the sorted paths that differ between two tree-ish objects.
// Renames are reported as deletion of the old path and addition of the new path.
func DiffTreePaths(target, from, to string) ([]string, bool) {
	if from == "" || to == "" {
		return nil, false
	}
	out, _, err := text(target, "diff", "--name-only", "-z", "--no-renames", from, to)
	if err != nil {
		return nil, false
	}
	seen := make(map[string]bool)
	paths := make([]string, 0)
	for _, token := range strings.Split(out, "\x00") {
		if token == "" || seen[token] {
			continue
		}
		seen[token] = true
		paths = append(paths, token)
	}
	sort.Strings(paths)
	return paths, true
}

func DiffNumStat(target, rev string) (int, int, int) {
	out, _, err := text(target, "diff", "--numstat", rev)
	if err != nil {
		out, _, err = text(target, "diff", "--numstat", "--cached")
	}
	if err != nil {
		return 0, 0, 0
	}
	files, added, deleted := 0, 0, 0
	for _, line := range splitLines(out) {
		parts := strings.Split(line, "\t")
		if len(parts) < 3 {
			continue
		}
		files++
		if value, convErr := strconv.Atoi(parts[0]); convErr == nil && value >= 0 && isDigits(parts[0]) {
			added += value
		}
		if value, convErr := strconv.Atoi(parts[1]); convErr == nil && value >= 0 && isDigits(parts[1]) {
			deleted += value
		}
	}
	return files, added, deleted
}

func isDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

type diffCursor struct {
	file string
	line int
}

func consumeDiffLine(raw string, cursor *diffCursor, out *[]AddedLine) {
	switch {
	case strings.HasPrefix(raw, "+++ b/"):
		cursor.file = raw[6:]
	case strings.HasPrefix(raw, "+++ "):
		cursor.file = ""
	case strings.HasPrefix(raw, "@@"):
		rest := raw
		if index := strings.Index(raw, "+"); index >= 0 {
			rest = raw[index+1:]
		} else {
			rest = ""
		}
		number := rest
		if index := strings.IndexAny(number, " ,"); index >= 0 {
			number = number[:index]
		}
		if value, err := strconv.Atoi(number); err == nil && value >= 0 {
			cursor.line = value
		} else {
			cursor.line = 0
		}
	case strings.HasPrefix(raw, "+") && cursor.file != "":
		*out = append(*out, AddedLine{Rel: cursor.file, No: cursor.line, Text: raw[1:]})
		cursor.line++
	}
}

func AddedLines(target, rev string) []AddedLine {
	entries, ok := StatusEntries(target)
	if !ok {
		entries = nil
	}
	return AddedLinesWithEntries(target, rev, entries)
}

// AddedLinesWithEntries parses added diff lines vs rev and appends untracked
// file contents from the caller-supplied status entries without re-running git status.
func AddedLinesWithEntries(target, rev string, entries []Entry) []AddedLine {
	out, _, err := text(target, "-c", "core.quotePath=false", "diff", "--no-color", "--unified=0", "--no-renames", rev)
	tracked := []AddedLine{}
	if err == nil {
		cursor := diffCursor{}
		for _, raw := range splitLines(out) {
			consumeDiffLine(raw, &cursor, &tracked)
		}
	}
	for _, entry := range entries {
		if entry.Code != "??" {
			continue
		}
		path := filepath.Join(target, filepath.FromSlash(entry.Rel))
		info, statErr := os.Stat(path)
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		body, readErr := os.ReadFile(path)
		if readErr != nil {
			continue
		}
		clean := strings.ToValidUTF8(string(body), "\uFFFD")
		for index, line := range splitLines(clean) {
			tracked = append(tracked, AddedLine{Rel: entry.Rel, No: index + 1, Text: line})
		}
	}
	return tracked
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	parts := strings.Split(normalized, "\n")
	if len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

// VisibleFiles verifies Git sees exactly the given sorted root files (not ignored).
func VisibleFiles(target string, files []string) bool {
	sorted := append([]string(nil), files...)
	sort.Strings(sorted)
	args := []string{"--literal-pathspecs", "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--"}
	args = append(args, sorted...)
	out, _, err := run(target, nil, args...)
	if err != nil {
		return false
	}
	visible := make(map[string]struct{})
	for _, token := range strings.Split(string(out), "\x00") {
		if token != "" {
			visible[token] = struct{}{}
		}
	}
	if len(visible) != len(sorted) {
		return false
	}
	for _, name := range sorted {
		if _, ok := visible[name]; !ok {
			return false
		}
	}
	return true
}

// WorktreeTreeHash hashes worktree contents for the real index's tracked path set plus
// non-ignored untracked files using a throwaway index populated from ls-files entries (no
// cached stat or assume/skip flags carried over). The real index is only read by git ls-files
// and never written or locked; a corrupt index fails closed instead of signing a partial tree.
func WorktreeTreeHash(target string) (string, bool) {
	root, ok := Toplevel(target)
	if !ok {
		return "", false
	}
	return WorktreeTreeHashForRoot(root)
}

// WorktreeTreeHashForRoot hashes worktree contents for an already-resolved
// repository toplevel without invoking an extra rev-parse --show-toplevel.
func WorktreeTreeHashForRoot(root string) (string, bool) {
	if root == "" {
		return "", false
	}
	baseEnv := withoutEnv(os.Environ(), "GIT_INDEX_FILE")
	staged, _, err := run(root, baseEnv, "ls-files", "--stage", "-z", "--full-name")
	if err != nil {
		return "", false
	}
	tmp, err := os.MkdirTemp("", "dfs-index-")
	if err != nil {
		return "", false
	}
	defer os.RemoveAll(tmp)
	env := append(append([]string(nil), baseEnv...), "GIT_INDEX_FILE="+filepath.Join(tmp, "index"))
	if len(staged) > 0 {
		if _, ok := runSnapshotGit(root, env, staged, "update-index", "-z", "--index-info"); !ok {
			return "", false
		}
	}
	if _, ok := runSnapshotGit(root, env, nil, "add", "-A"); !ok {
		return "", false
	}
	out, ok := runSnapshotGit(root, env, nil, "write-tree")
	tree := strings.TrimSpace(string(out))
	if !ok || tree == "" {
		return "", false
	}
	return tree, true
}

func runSnapshotGit(dir string, env []string, input []byte, args ...string) ([]byte, bool) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = env
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	out, err := cmd.Output()
	return out, err == nil
}

func withoutEnv(env []string, key string) []string {
	prefix := key + "="
	filtered := make([]string, 0, len(env))
	for _, item := range env {
		if !strings.HasPrefix(item, prefix) {
			filtered = append(filtered, item)
		}
	}
	return filtered
}
