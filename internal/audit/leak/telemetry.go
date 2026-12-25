package leak

import (
	"regexp"
	"strings"
)

var (
	telemetryFileURIRegex = regexp.MustCompile(`(?i)file://[^\s"'` + "`" + `),;\]}>]+`)
	telemetryWinPathRegex = regexp.MustCompile(`(^|[^A-Za-z0-9_])([A-Za-z]:[\\/][^\s"'` + "`" + `),;\]}>]*)`)
	telemetryUNCPathRegex = regexp.MustCompile(`\\\\[^\s"'` + "`" + `),;\]}>]+`)
	telemetryPOSIXRegex   = regexp.MustCompile(`(^|[\s="'(:,\x60\[{<;])(/(?:(?:home|Users|tmp|var|etc|opt|root|mnt|private|usr|srv|data|workspace|work)(?:/[^\s"'` + "`" + `),;\]}>]*)?|[A-Za-z0-9._-]+(?:/[^\s"'` + "`" + `),;\]}>]+)+))`)
)

// SanitizeTelemetryDetail redacts secrets via RedactSecrets, strips absolute
// host paths across POSIX/Windows/UNC/file URIs, and collapses whitespace to
// one line suitable for bounded local telemetry.
func SanitizeTelemetryDetail(text string) string {
	if text == "" {
		return ""
	}
	safe, _ := RedactSecrets(text, nil)
	safe = telemetryFileURIRegex.ReplaceAllString(safe, "<path>")
	safe = telemetryWinPathRegex.ReplaceAllString(safe, "${1}<path>")
	safe = telemetryUNCPathRegex.ReplaceAllString(safe, "<path>")
	safe = telemetryPOSIXRegex.ReplaceAllString(safe, "${1}<path>")
	return strings.Join(strings.Fields(safe), " ")
}
