package run

import (
	"bytes"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

const maxGoModScanBytes = 1 << 20 // 1 MiB bounded read-only scan

// hasGoModReplaceDirective reports whether the go.mod at path may contain a
// replace directive (single-line or block) or cannot be scanned unambiguously
// within bounds. Returning true instructs the caller to invoke native
// `go mod edit -json` for full fidelity.
func hasGoModReplaceDirective(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return true
	}
	if info.Size() > maxGoModScanBytes {
		return true
	}
	file, err := os.Open(path)
	if err != nil {
		return true
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxGoModScanBytes+1))
	if err != nil || len(data) > maxGoModScanBytes {
		return true
	}
	return scanGoModMayHaveReplace(data)
}

func scanGoModMayHaveReplace(data []byte) bool {
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return true
	}
	normalized := strings.ReplaceAll(string(data), "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	for _, line := range strings.Split(normalized, "\n") {
		stripped, ok := stripGoModLineComment(line)
		if !ok {
			return true
		}
		if strings.Contains(stripped, "/*") {
			return true
		}
		trimmed := strings.TrimLeft(stripped, " \t")
		if trimmed == "" {
			continue
		}
		if goModFirstToken(trimmed) == "replace" {
			return true
		}
	}
	return false
}

// stripGoModLineComment removes a // comment outside double-quoted strings.
// Returns ok=false on raw backtick strings or unclosed double-quoted strings so
// the caller defers to `go mod edit -json`.
func stripGoModLineComment(line string) (string, bool) {
	inQuote := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if inQuote {
			if ch == '\\' {
				if i+1 >= len(line) {
					return "", false
				}
				i++
				continue
			}
			if ch == '"' {
				inQuote = false
			}
			continue
		}
		if ch == '`' {
			return "", false
		}
		if ch == '"' {
			inQuote = true
			continue
		}
		if ch == '/' && i+1 < len(line) && line[i+1] == '/' {
			return line[:i], true
		}
	}
	if inQuote {
		return "", false
	}
	return line, true
}

func goModFirstToken(trimmed string) string {
	end := strings.IndexAny(trimmed, " \t()\"=")
	if end < 0 {
		return trimmed
	}
	return trimmed[:end]
}
