package run

import "github.com/ROM4n2/defensive-cli/v5/internal/config"

// InspectSchema returns the read-only commented `.dfs.toml` configuration
// reference for the running binary without requiring a Git repository or
// parsing an existing `.dfs.toml`.
func InspectSchema() InspectResult {
	return InspectResult{
		ExitCode: 0,
		TOML:     config.ConfigSchemaTOML(),
		Action:   "review the commented options above; propose edits to protected .dfs.toml for user approval.",
	}
}
