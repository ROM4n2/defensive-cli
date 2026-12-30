package git

import (
	"os"
	"path/filepath"
	"strings"
)

// ReadOnlyWorktreeDiff holds the current worktree tree hash, status delta from
// a baseline tree, and optional blob hashes computed strictly without writing
// to the real index or `.git/objects/`.
type ReadOnlyWorktreeDiff struct {
	CurrentTree string
	Changes     []TreeChange
	Blobs       map[string]string
}

func withReadOnlySnapshot(root string, allowFallback bool, fn func(tree string, env []string) bool) (string, bool) {
	if root == "" {
		return "", false
	}
	baseEnv := withoutEnv(withoutEnv(os.Environ(), "GIT_INDEX_FILE"), "GIT_OPTIONAL_LOCKS")
	baseEnv = append(baseEnv, "GIT_OPTIONAL_LOCKS=0")

	out, _, err := run(root, baseEnv, "rev-parse", "--git-path", "objects")
	if err != nil {
		return "", false
	}
	objDir := strings.TrimSpace(string(out))
	if objDir == "" {
		return "", false
	}
	if !filepath.IsAbs(objDir) {
		objDir = filepath.Join(root, objDir)
	}
	objDir, err = filepath.Abs(objDir)
	if err != nil {
		return "", false
	}
	if strings.ContainsRune(objDir, os.PathListSeparator) || strings.ContainsAny(objDir, "\"\r\n") {
		if allowFallback && fn == nil {
			return WorktreeTreeHashForRoot(root)
		}
		return "", false
	}

	alternates := objDir
	if existing := strings.TrimSpace(os.Getenv("GIT_ALTERNATE_OBJECT_DIRECTORIES")); existing != "" {
		alternates = objDir + string(os.PathListSeparator) + existing
	}

	staged, _, err := run(root, baseEnv, "ls-files", "--stage", "-z", "--full-name")
	if err != nil {
		return "", false
	}
	tmp, err := os.MkdirTemp("", "dfs-ro-snapshot-")
	if err != nil {
		return "", false
	}
	defer os.RemoveAll(tmp)
	tmpObj := filepath.Join(tmp, "objects")
	if err := os.MkdirAll(tmpObj, 0o700); err != nil {
		return "", false
	}

	env := withoutEnv(withoutEnv(baseEnv, "GIT_OBJECT_DIRECTORY"), "GIT_ALTERNATE_OBJECT_DIRECTORIES")
	env = append(env,
		"GIT_INDEX_FILE="+filepath.Join(tmp, "index"),
		"GIT_OBJECT_DIRECTORY="+tmpObj,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES="+alternates,
	)
	if len(staged) > 0 {
		if _, ok := runSnapshotGit(root, env, staged, "update-index", "-z", "--index-info"); !ok {
			return "", false
		}
	}
	if _, ok := runSnapshotGit(root, env, nil, "add", "-A"); !ok {
		return "", false
	}
	treeOut, ok := runSnapshotGit(root, env, nil, "write-tree")
	tree := strings.TrimSpace(string(treeOut))
	if !ok || tree == "" {
		return "", false
	}
	if fn != nil && !fn(tree, env) {
		return "", false
	}
	return tree, true
}

// WorktreeTreeHashReadOnlyForRoot computes the exact same worktree tree hash
// as WorktreeTreeHashForRoot without writing to the real index or the
// repository's object database (using a throwaway GIT_OBJECT_DIRECTORY backed
// by GIT_ALTERNATE_OBJECT_DIRECTORIES and GIT_OPTIONAL_LOCKS=0). This keeps
// read-only viewers like `dfs-cli receipt` free of `.git/objects/` writes and
// prevents filesystem watcher feedback loops.
func WorktreeTreeHashReadOnlyForRoot(root string) (string, bool) {
	return withReadOnlySnapshot(root, true, nil)
}

// DiffWorktreeFromTreeReadOnly computes the current worktree tree hash, the
// `--no-renames` status delta from fromTree, and optionally all blob SHAs in
// the current worktree — strictly without modifying the real index or writing
// any loose object to `.git/objects/`.
func DiffWorktreeFromTreeReadOnly(root, fromTree string, includeBlobs bool) (ReadOnlyWorktreeDiff, bool) {
	if !isHexTreeHash(fromTree) {
		return ReadOnlyWorktreeDiff{}, false
	}
	var result ReadOnlyWorktreeDiff
	tree, ok := withReadOnlySnapshot(root, false, func(toTree string, env []string) bool {
		rawDiff, _, err := run(root, env, "-c", "core.fsmonitor=false", "-c", "core.quotePath=false",
			"diff", "--no-ext-diff", "--no-textconv", "--name-status", "-z", "--no-renames", fromTree, toTree, "--")
		if err != nil {
			return false
		}
		changes, parsed := parseDiffTreeStatus(rawDiff)
		if !parsed {
			return false
		}
		result.Changes = changes
		if includeBlobs {
			rawTree, _, err := run(root, env, "-c", "core.fsmonitor=false", "-c", "core.quotePath=false",
				"ls-tree", "-r", "-z", toTree)
			if err != nil {
				return false
			}
			blobs, parsed := parseTreeBlobHashes(rawTree)
			if !parsed {
				return false
			}
			result.Blobs = blobs
		}
		return true
	})
	if !ok {
		return ReadOnlyWorktreeDiff{}, false
	}
	result.CurrentTree = tree
	return result, true
}
