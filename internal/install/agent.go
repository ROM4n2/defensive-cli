package install

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ROM4n2/defensive-cli/v5/internal/fsio"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
)

const piManagedHeader = "// Managed by dfs-cli: Pi stop adapter"

//go:embed templates/pi-stop.ts
var piExtensionRaw []byte

func piExtensionBody() []byte {
	return bytes.ReplaceAll(piExtensionRaw, []byte("\r\n"), []byte("\n"))
}

func posix(path string) string {
	return filepath.ToSlash(path)
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func isSymlink(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

// resolveLenient mirrors pathlib.Path.resolve(strict=False): resolve symlinks on the
// longest existing prefix, then reattach the remaining suffix.
func resolveLenient(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	current := abs
	var suffix []string
	for {
		if resolved, evalErr := filepath.EvalSymlinks(current); evalErr == nil {
			for index := len(suffix) - 1; index >= 0; index-- {
				resolved = filepath.Join(resolved, suffix[index])
			}
			return filepath.Clean(resolved), nil
		}
		parent := filepath.Dir(current)
		if parent == current {
			return abs, nil
		}
		suffix = append(suffix, filepath.Base(current))
		current = parent
	}
}

func resolvedPosixPath(path string) string {
	if resolved, err := resolveLenient(path); err == nil {
		return posix(resolved)
	}
	return posix(path)
}

func pathsEqual(left, right string) bool {
	left = filepath.Clean(left)
	right = filepath.Clean(right)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(left, right)
	}
	return left == right
}

func resolvedMatchesAbsolute(path string) bool {
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	resolved, err := resolveLenient(path)
	if err != nil {
		return false
	}
	return pathsEqual(abs, resolved)
}

// resolveCLIBin resolves dfs-cli to a forward-slash path usable from Git's POSIX shell.
func resolveCLIBin() string {
	if found, err := exec.LookPath("dfs-cli"); err == nil && found != "" {
		return resolvedPosixPath(found)
	}
	argv0 := os.Args[0]
	if strings.HasPrefix(strings.ToLower(filepath.Base(argv0)), "dfs-cli") && isRegularFile(argv0) {
		return resolvedPosixPath(argv0)
	}
	return "dfs-cli"
}

// classifyHookTarget returns a repo-relative POSIX path when hookPath resides
// inside repoRoot so shared <common-git-dir>/dfs-hooks resolves against each
// linked worktree's own checkout. External hooks retain their resolved path.
func classifyHookTarget(repoRoot, hookPath string) (relPath, absPath string) {
	if hookPath == "" {
		return "", ""
	}
	resolvedRoot, errRoot := resolveLenient(repoRoot)
	resolvedHook, errHook := resolveLenient(hookPath)
	if errRoot == nil && errHook == nil {
		if rel, err := filepath.Rel(resolvedRoot, resolvedHook); err == nil &&
			!filepath.IsAbs(rel) && rel != "." && rel != ".." &&
			!strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return filepath.ToSlash(rel), ""
		}
	}
	return "", resolvedPosixPath(hookPath)
}

func renderHook(template []byte, upstreamRel, upstreamAbs, cliBin string) []byte {
	text := strings.ReplaceAll(string(template), "\r\n", "\n")
	text = strings.ReplaceAll(text, "__DFS_CLI_BIN__", cliBin)
	text = strings.ReplaceAll(text, "__UPSTREAM_HOOK_REL__", upstreamRel)
	text = strings.ReplaceAll(text, "__UPSTREAM_HOOK__", upstreamAbs)
	return []byte(text)
}

func isDfsScaffold(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	head := make([]byte, 400)
	count, _ := io.ReadFull(file, head)
	text := string(head[:count])
	for _, marker := range dfsScaffoldMarkers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func detectUpstream(root, gdir string) string {
	ours := resolvedPosixPath(filepath.Join(gdir, hookDirName))
	candidates := make([]string, 0, len(upstreamCandidates)+2)
	if configured := git.ConfigGet(root, "core.hooksPath"); configured != "" {
		if filepath.IsAbs(configured) {
			candidates = append(candidates, configured)
		} else {
			candidates = append(candidates, filepath.Join(root, configured))
		}
	}
	for _, rel := range upstreamCandidates {
		candidates = append(candidates, filepath.Join(root, rel))
	}
	candidates = append(candidates, filepath.Join(gdir, "hooks"))
	for _, directory := range candidates {
		resolvedDir := resolvedPosixPath(directory)
		if pathsEqual(filepath.FromSlash(resolvedDir), filepath.FromSlash(ours)) {
			continue
		}
		for _, name := range []string{"pre-commit", "pre-commit.adopted"} {
			hook := filepath.Join(directory, name)
			if isRegularFile(hook) && !isDfsScaffold(hook) {
				return resolvedPosixPath(hook)
			}
		}
	}
	return ""
}

func piExtensionTarget(root string) (string, error) {
	target := filepath.Join(root, filepath.FromSlash(piExtension))
	for _, path := range []string{filepath.Dir(filepath.Dir(target)), filepath.Dir(target), target} {
		if isSymlink(path) || !resolvedMatchesAbsolute(path) {
			return "", fmt.Errorf("%s: refusing to follow a Pi extension link", posix(path))
		}
	}
	info, statErr := os.Stat(target)
	if statErr == nil {
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("%s: existing unmanaged Pi extension; will not overwrite it", posix(target))
		}
		body, readErr := os.ReadFile(target)
		if readErr != nil || !bytes.HasPrefix(body, []byte(piManagedHeader+"\n")) {
			return "", fmt.Errorf("%s: existing unmanaged Pi extension; will not overwrite it", posix(target))
		}
	} else if !os.IsNotExist(statErr) {
		return "", fmt.Errorf("%s: existing unmanaged Pi extension; will not overwrite it", posix(target))
	}
	return target, nil
}

func (in *installer) installPiExtension(target string) error {
	excludePath, ok := git.GitPath(in.root, "info/exclude")
	if !ok {
		return fmt.Errorf("%s: cannot resolve Git's local exclude file", posix(in.root))
	}
	note, err := ensureLines(excludePath, []string{"/" + piExtension}, "# Local DFS Pi adapter", in.dryRun, "private exclude")
	if err != nil {
		return err
	}
	in.add(EventOK, note)
	body := piExtensionBody()
	if isRegularFile(target) {
		if existing, readErr := os.ReadFile(target); readErr == nil && bytes.Equal(existing, body) {
			in.add(EventOK, fmt.Sprintf("%s: Pi extension already wired", posix(target)))
			return nil
		}
	}
	if in.dryRun {
		in.add(EventDry, fmt.Sprintf("would write Pi extension into %s", posix(target)))
		return nil
	}
	if err := fsio.AtomicReplace(target, body); err != nil {
		return err
	}
	in.add(EventOK, fmt.Sprintf("wrote Pi extension into %s", posix(target)))
	return nil
}

func (in *installer) installClaudeStopHook() error {
	target := filepath.Join(in.root, ".claude", "settings.json")
	payload := map[string]any{}
	if info, statErr := os.Stat(target); statErr == nil && info.Mode().IsRegular() {
		body, err := os.ReadFile(target)
		if err != nil {
			return err
		}
		text := string(body)
		if text == "" {
			text = "{}"
		}
		loaded, parseErr := decodeJSONStrict(text)
		if parseErr != nil {
			return fmt.Errorf("%s is not valid JSON: %v", posix(target), parseErr)
		}
		object, ok := loaded.(map[string]any)
		if !ok {
			return fmt.Errorf("%s must contain a JSON object", posix(target))
		}
		payload = object
	} else if statErr != nil && !os.IsNotExist(statErr) {
		return statErr
	}

	hooksRaw, exists := payload["hooks"]
	var hooks map[string]any
	if !exists {
		hooks = map[string]any{}
		payload["hooks"] = hooks
	} else if parsed, ok := hooksRaw.(map[string]any); ok {
		hooks = parsed
	} else {
		return fmt.Errorf("%s: 'hooks' must be an object", posix(target))
	}

	stopRaw, stopExists := hooks["Stop"]
	var stopEntries []any
	if !stopExists {
		stopEntries = []any{}
	} else if parsed, ok := stopRaw.([]any); ok {
		stopEntries = parsed
	} else {
		return fmt.Errorf("%s: 'hooks.Stop' must be an array", posix(target))
	}

	updated, changed := updateStopCommands(stopEntries)
	hooks["Stop"] = updated
	if !changed {
		in.add(EventOK, fmt.Sprintf("%s: Stop hook already wired", posix(target)))
		return nil
	}
	body, err := encodePrettyJSON(payload)
	if err != nil {
		return err
	}
	if in.dryRun {
		in.add(EventOK, fmt.Sprintf("would write Stop hook into %s", posix(target)))
		return nil
	}
	if err := fsio.AtomicReplace(target, body); err != nil {
		return err
	}
	in.add(EventOK, fmt.Sprintf("wrote Stop hook into %s", posix(target)))
	return nil
}

func updateStopCommands(entries []any) ([]any, bool) {
	wired := false
	migrated := false
	for _, entry := range entries {
		entryMap, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		hooksList, ok := entryMap["hooks"].([]any)
		if !ok {
			continue
		}
		for _, hook := range hooksList {
			hookMap, ok := hook.(map[string]any)
			if !ok {
				continue
			}
			if hookType, _ := hookMap["type"].(string); hookType != "command" {
				continue
			}
			command, _ := hookMap["command"].(string)
			if command == legacyStopCommand {
				hookMap["command"] = stopHookCommand
				migrated = true
				command = stopHookCommand
			}
			if command == stopHookCommand {
				wired = true
			}
		}
	}
	if !wired {
		entries = append(entries, map[string]any{
			"matcher": "",
			"hooks":   []any{map[string]any{"type": "command", "command": stopHookCommand}},
		})
	}
	return entries, migrated || !wired
}

func decodeJSONStrict(text string) (any, error) {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, errors.New("extra data")
		}
		return nil, err
	}
	return value, nil
}

func encodePrettyJSON(payload any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(payload); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}
