package check

import (
	"fmt"
	"time"

	"github.com/ROM4n2/defensive-cli/internal/audit/leak"
	"github.com/ROM4n2/defensive-cli/internal/git"
	"github.com/ROM4n2/defensive-cli/internal/storage"
)

// SlowCheckThreshold is the single duration budget above which check emits slow_check.
const SlowCheckThreshold = 2 * time.Second

var slowCheckThreshold = SlowCheckThreshold

// recordCheckEvent persists a single best-effort, redacted CLI friction event.
// Write failures are ignored so telemetry never alters gate verdicts.
func recordCheckEvent(gitDir, kind, version, detail string) {
	if gitDir == "" {
		return
	}
	_ = storage.AppendCLIEvent(storage.CLIEventsPath(gitDir), storage.CLIEvent{
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Kind:      kind,
		Command:   "check",
		Version:   version,
		Detail:    leak.SanitizeTelemetryDetail(detail),
	})
}

func recordCheckEventForRoot(root, kind, version, detail string) {
	if root == "" {
		return
	}
	if gitDir, ok := git.Dir(root); ok {
		recordCheckEvent(gitDir, kind, version, detail)
	}
}

func recordSlowCheck(gitDir, mode, version string, elapsed time.Duration) {
	if elapsed <= slowCheckThreshold {
		return
	}
	recordCheckEvent(gitDir, storage.CLIEventSlowCheck, version, fmt.Sprintf("%s took %.2fs", mode, elapsed.Seconds()))
}
