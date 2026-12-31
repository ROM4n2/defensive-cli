package run

import "github.com/ROM4n2/defensive-cli/v5/internal/config"

const maxGoModScanBytes = config.MaxGoModScanBytes

// hasGoModReplaceDirective delegates to the single-source scanner in internal/config.
func hasGoModReplaceDirective(path string) bool {
	return config.HasGoModReplaceDirective(path)
}

func scanGoModMayHaveReplace(data []byte) bool {
	return config.GoModMayHaveReplace(data)
}
