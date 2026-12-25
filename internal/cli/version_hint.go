package cli

import "fmt"

// appendVersionHint appends the running binary version hint to [NEXT] actions
// when .dfs.toml fails due to unknown section or key names.
func appendVersionHint(action string, unknownKey bool) string {
	if !unknownKey {
		return action
	}
	return fmt.Sprintf("%s (dfs-cli %s — check 'dfs-cli --version' or upgrade if .dfs.toml uses newer keys)", action, version)
}
