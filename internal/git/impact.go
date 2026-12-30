package git

import (
	"os"
	"sort"
	"strings"
)

// TreeChange describes one changed file status and repo-relative slash path.
type TreeChange struct {
	Status string
	Path   string
}

func isHexTreeHash(tree string) bool {
	if len(tree) != 40 && len(tree) != 64 {
		return false
	}
	for _, c := range tree {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

// ImpactChangedPaths reads the tracked delta from a receipt tree and adds
// untracked nonignored files. It never populates the index or writes a tree.
// Add/delete/rename/unmerged paths require whole-suite review.
func ImpactChangedPaths(root, tree string) ([]string, bool) {
	if !isHexTreeHash(tree) {
		return nil, false
	}
	env := append(withoutEnv(os.Environ(), "GIT_OPTIONAL_LOCKS"), "GIT_OPTIONAL_LOCKS=0")
	raw, _, err := run(root, env, "-c", "core.fsmonitor=false", "diff", "--no-ext-diff", "--no-textconv", "--name-status", "-z", "--no-renames", tree, "--")
	if err != nil {
		return nil, false
	}
	untracked, _, err := run(root, env, "-c", "core.fsmonitor=false", "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil || len(untracked) != 0 {
		return nil, false
	}
	if len(raw) == 0 {
		return []string{}, true
	}
	fields := strings.Split(string(raw), "\x00")
	if fields[len(fields)-1] != "" || len(fields)%2 != 1 {
		return nil, false
	}
	paths := make([]string, 0, len(fields)/2)
	for i := 0; i < len(fields)-1; i += 2 {
		if fields[i] != "M" || fields[i+1] == "" {
			return nil, false
		}
		paths = append(paths, fields[i+1])
	}
	return paths, true
}

func parseDiffTreeStatus(raw []byte) ([]TreeChange, bool) {
	if len(raw) == 0 {
		return []TreeChange{}, true
	}
	fields := strings.Split(string(raw), "\x00")
	if fields[len(fields)-1] != "" || len(fields)%2 != 1 {
		return nil, false
	}
	changes := make([]TreeChange, 0, len(fields)/2)
	for i := 0; i < len(fields)-1; i += 2 {
		status := strings.TrimSpace(fields[i])
		path := fields[i+1]
		if status == "" || path == "" {
			return nil, false
		}
		changes = append(changes, TreeChange{Status: status, Path: path})
	}
	sort.Slice(changes, func(i, j int) bool {
		if changes[i].Path != changes[j].Path {
			return changes[i].Path < changes[j].Path
		}
		return changes[i].Status < changes[j].Status
	})
	return changes, true
}

// DiffTreeStatus returns sorted (status, path) entries between two tree hashes
// with --no-renames so renames surface explicitly as D + A.
func DiffTreeStatus(root, fromTree, toTree string) ([]TreeChange, bool) {
	if !isHexTreeHash(fromTree) || !isHexTreeHash(toTree) {
		return nil, false
	}
	env := append(withoutEnv(os.Environ(), "GIT_OPTIONAL_LOCKS"), "GIT_OPTIONAL_LOCKS=0")
	raw, _, err := run(root, env, "-c", "core.fsmonitor=false", "-c", "core.quotePath=false",
		"diff", "--no-ext-diff", "--no-textconv", "--name-status", "-z", "--no-renames", fromTree, toTree, "--")
	if err != nil {
		return nil, false
	}
	return parseDiffTreeStatus(raw)
}

func parseTreeBlobHashes(raw []byte) (map[string]string, bool) {
	hashes := make(map[string]string)
	for _, entry := range strings.Split(string(raw), "\x00") {
		if entry == "" {
			continue
		}
		meta, path, found := strings.Cut(entry, "\t")
		if !found || path == "" {
			return nil, false
		}
		parts := strings.Fields(meta)
		if len(parts) != 3 {
			return nil, false
		}
		if parts[1] != "blob" {
			continue
		}
		hashes[path] = parts[2]
	}
	return hashes, true
}

// TreeBlobHashes maps every blob path in tree to its Git object SHA via ls-tree -r -z.
func TreeBlobHashes(root, tree string) (map[string]string, bool) {
	if !isHexTreeHash(tree) {
		return nil, false
	}
	env := append(withoutEnv(os.Environ(), "GIT_OPTIONAL_LOCKS"), "GIT_OPTIONAL_LOCKS=0")
	raw, _, err := run(root, env, "-c", "core.fsmonitor=false", "-c", "core.quotePath=false", "ls-tree", "-r", "-z", tree)
	if err != nil {
		return nil, false
	}
	return parseTreeBlobHashes(raw)
}
