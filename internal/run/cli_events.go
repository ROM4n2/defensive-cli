package run

import (
	"os"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/audit/leak"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

// HeartbeatStalledThreshold bounds when prolonged idle output emits a
// heartbeat_stalled telemetry event (distinct from the 20s terminal display marker).
const HeartbeatStalledThreshold = 60 * time.Second

var runHeartbeatStalledThreshold = HeartbeatStalledThreshold

// recordRunEvent persists a single best-effort, redacted CLI friction event.
// Write failures are ignored so telemetry never alters gate verdicts or teardown.
func recordRunEvent(gitDir, kind, version, detail string) {
	recordRunEventWithSeverity(gitDir, "", kind, version, detail)
}

func recordRunEventWithSeverity(gitDir, severity, kind, version, detail string) {
	if gitDir == "" {
		return
	}
	_ = storage.AppendCLIEvent(storage.CLIEventsPath(gitDir), storage.CLIEvent{
		Timestamp: nowUTC(),
		Severity:  severity,
		Kind:      kind,
		Command:   "run",
		Version:   version,
		Detail:    leak.SanitizeTelemetryDetail(detail),
	})
}

func recordRunEventForRoot(root, kind, version, detail string) {
	recordRunEventForRootWithSeverity(root, "", kind, version, detail)
}

func recordRunEventForRootWithSeverity(root, severity, kind, version, detail string) {
	if root == "" {
		return
	}
	if gitDir, ok := git.Dir(root); ok {
		recordRunEventWithSeverity(gitDir, severity, kind, version, detail)
	}
}

func recordCleanupIncomplete(root, version string, err error) {
	if err == nil {
		return
	}
	recordRunEventForRoot(root, storage.CLIEventCleanupIncomplete, version, err.Error())
}

func isExistingRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
