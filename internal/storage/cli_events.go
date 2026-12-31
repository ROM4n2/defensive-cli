package storage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ROM4n2/defensive-cli/v5/internal/fsio"
)

const (
	CLIEventsFileName      = "dfs-cli-events.jsonl"
	CLIEventsMaxEntries    = 50
	CLIEventsMaxBytes      = 32 * 1024
	CLIEventsReadMaxBytes  = 128 * 1024
	CLIEventMaxDetailBytes = 200

	CLIEventImpactFallback        = "impact_fallback"
	CLIEventCorruptStateDiscarded = "corrupt_state_discarded"
	CLIEventCleanupIncomplete     = "cleanup_incomplete"
	CLIEventConfigVersionMismatch = "config_version_mismatch"
	CLIEventSlowCheck             = "slow_check"
	CLIEventHeartbeatStalled      = "heartbeat_stalled"
	CLIEventHookUpstreamAnomaly   = "hook_upstream_anomaly"
	CLIEventReceiptDegraded       = "receipt_degraded"
	CLIEventUnmatchedDiffRunner   = "unmatched_diff_runner"
	CLIEventOutputSNRFallback     = "output_snr_fallback"

	CLIEventSeverityWarn  = "warn"
	CLIEventSeverityError = "error"
)

var knownCLIEventKinds = map[string]bool{
	CLIEventImpactFallback:        true,
	CLIEventCorruptStateDiscarded: true,
	CLIEventCleanupIncomplete:     true,
	CLIEventConfigVersionMismatch: true,
	CLIEventSlowCheck:             true,
	CLIEventHeartbeatStalled:      true,
	CLIEventHookUpstreamAnomaly:   true,
	CLIEventReceiptDegraded:       true,
	CLIEventUnmatchedDiffRunner:   true,
	CLIEventOutputSNRFallback:     true,
}

// CLIEvent records one bounded local CLI friction event under <git-dir>/.
type CLIEvent struct {
	Timestamp string `json:"timestamp"`
	Severity  string `json:"severity,omitempty"`
	Kind      string `json:"kind"`
	Command   string `json:"command"`
	Version   string `json:"version"`
	Detail    string `json:"detail"`
}

// IsKnownCLIEventKind reports whether kind is in the telemetry whitelist.
func IsKnownCLIEventKind(kind string) bool {
	return knownCLIEventKinds[kind]
}

// CLIEventsPath returns the event ring-buffer path inside gitDir.
func CLIEventsPath(gitDir string) string {
	return filepath.Join(gitDir, CLIEventsFileName)
}

// LoadCLIEvents reads up to the latest CLIEventsMaxEntries valid whitelisted
// events from path, skipping corrupt, truncated, or unknown lines cleanly.
func LoadCLIEvents(path string) []CLIEvent {
	body, ok := readBoundedRegularFile(path, CLIEventsReadMaxBytes)
	if !ok {
		return nil
	}
	var events []CLIEvent
	for _, rawLine := range strings.Split(string(body), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		var ev CLIEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		if !IsKnownCLIEventKind(ev.Kind) {
			continue
		}
		ev.Detail = normalizeEventDetail(ev.Detail)
		ev.Command = normalizeEventField(ev.Command, 32)
		ev.Version = normalizeEventField(ev.Version, 32)
		ev.Timestamp = normalizeEventField(ev.Timestamp, 40)
		ev.Severity = normalizeEventSeverity(ev.Severity)
		events = append(events, ev)
	}
	if len(events) > CLIEventsMaxEntries {
		events = events[len(events)-CLIEventsMaxEntries:]
	}
	return events
}

// AppendCLIEvent atomically appends one whitelisted event to the bounded
// ring buffer, trimming oldest entries to satisfy entry and byte caps.
func AppendCLIEvent(path string, event CLIEvent) error {
	if !IsKnownCLIEventKind(event.Kind) {
		return fmt.Errorf("unknown CLI event kind: %q", event.Kind)
	}
	if strings.TrimSpace(event.Timestamp) == "" {
		event.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	event.Command = normalizeEventField(event.Command, 32)
	event.Version = normalizeEventField(event.Version, 32)
	event.Timestamp = normalizeEventField(event.Timestamp, 40)
	event.Severity = normalizeEventSeverity(event.Severity)
	event.Detail = normalizeEventDetail(event.Detail)

	events := LoadCLIEvents(path)
	events = append(events, event)
	if len(events) > CLIEventsMaxEntries {
		events = events[len(events)-CLIEventsMaxEntries:]
	}

	for {
		encoded, err := encodeCLIEvents(events)
		if err != nil {
			return err
		}
		if len(encoded) <= CLIEventsMaxBytes {
			return fsio.AtomicReplace(path, encoded)
		}
		if len(events) <= 1 {
			return fmt.Errorf("%s entry exceeds %d byte cap", CLIEventsFileName, CLIEventsMaxBytes)
		}
		events = events[1:]
	}
}

func encodeCLIEvents(events []CLIEvent) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	for _, ev := range events {
		if err := enc.Encode(ev); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func normalizeEventDetail(value string) string {
	return truncateUTF8(collapseControlAndSpace(value), CLIEventMaxDetailBytes)
}

func normalizeEventField(value string, maxBytes int) string {
	return truncateUTF8(collapseControlAndSpace(value), maxBytes)
}

func normalizeEventSeverity(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case CLIEventSeverityWarn:
		return CLIEventSeverityWarn
	case CLIEventSeverityError:
		return CLIEventSeverityError
	default:
		return ""
	}
}

func collapseControlAndSpace(value string) string {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, value)
	return strings.Join(strings.Fields(cleaned), " ")
}

func truncateUTF8(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return strings.TrimRightFunc(value[:cut], unicode.IsSpace)
}
