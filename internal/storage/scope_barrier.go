package storage

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/ROM4n2/defensive-cli/v5/internal/fsio"
)

const scopeInvalidatedName = "dfs-scope-invalidated"

func ScopeInvalidatedPath(gitDir string) string {
	return filepath.Join(gitDir, scopeInvalidatedName)
}

// ScopeBaselineInvalidated is conservative: only confirmed absence permits
// reuse of the prior receipt as a scope baseline.
func ScopeBaselineInvalidated(gitDir string) bool {
	_, err := os.Lstat(ScopeInvalidatedPath(gitDir))
	return !os.IsNotExist(err)
}

// MarkScopeBaselineInvalidated persists ordinary failure independently of the
// historical receipt. A counter write or separate acceptance cannot erase it.
func MarkScopeBaselineInvalidated(gitDir string) error {
	path := ScopeInvalidatedPath(gitDir)
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("scope invalidation marker is not a regular file: %s", path)
		}
		return nil
	}
	if !os.IsNotExist(err) {
		return err
	}
	return fsio.AtomicReplace(path, []byte("full verification required\n"))
}
