package git

import (
	"os"
	"strings"
)

// ImpactChangedPaths reads the tracked delta from a receipt tree and adds
// untracked nonignored files. It never populates the index or writes a tree.
// Add/delete/rename/unmerged paths require whole-suite review.
func ImpactChangedPaths(root, tree string) ([]string, bool) {
	if len(tree) != 40 && len(tree) != 64 {
		return nil, false
	}
	for _, c := range tree {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return nil, false
		}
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
