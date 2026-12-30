package git

import (
	"os"
	"path/filepath"
	"strings"
)

// WorktreeTreeHashReadOnlyForRoot computes the exact same worktree tree hash
// as WorktreeTreeHashForRoot without writing to the real index or the
// repository's object database (using a throwaway GIT_OBJECT_DIRECTORY backed
// by GIT_ALTERNATE_OBJECT_DIRECTORIES and GIT_OPTIONAL_LOCKS=0). This keeps
// read-only viewers like `dfs-cli receipt` free of `.git/objects/` writes and
// prevents filesystem watcher feedback loops.
func WorktreeTreeHashReadOnlyForRoot(root string) (string, bool) {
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
		return WorktreeTreeHashForRoot(root)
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
	return tree, true
}
