package run

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/process"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

// progressInterval matches the legacy base tick until non-TTY reporter backoff filters output.
var progressInterval = 10 * time.Second

// runPostExitWaitDelay bounds how long run waits after the main process exits for
// descendants holding stdout/stderr pipes to close. Matches Go's 5s minimum floor
// (cmd/go/internal/test) to avoid Windows antivirus false positives.
var runPostExitWaitDelay = 5 * time.Second

func emitProgress(options Options, event ProgressEvent) {
	if options.OnProgress != nil {
		options.OnProgress(event)
	}
}

func withHeartbeat(request process.Request, options Options, argv []string) process.Request {
	if request.PostExitWaitDelay == 0 && runPostExitWaitDelay > 0 {
		request.PostExitWaitDelay = runPostExitWaitDelay
	}
	if options.OnProgress == nil || progressInterval <= 0 {
		return request
	}
	request.Heartbeat = progressInterval
	previewFn, signalFn := options.previewPolicy.previewWithSignal(argv)
	request.Preview = previewFn
	var stalledRecorded atomic.Bool
	request.OnHeartbeat = func(heartbeat process.Heartbeat) {
		sig, detail := signalFn()
		lastOut := heartbeat.LastOutput
		hasOut := heartbeat.HasOutput
		if strings.HasPrefix(heartbeat.LastOutput, "[NOTE] output withheld:") {
			sig = HeartbeatWithheld
		} else if heartbeat.MainExited {
			sig = HeartbeatPostExit
		} else if detail != "" {
			switch sig {
			case HeartbeatPostExit, HeartbeatFailure, HeartbeatWithheld:
				lastOut = detail
				hasOut = true
			case HeartbeatRoutine:
				if strings.HasPrefix(detail, "running:") || strings.HasPrefix(detail, "running (") || strings.Contains(detail, "package(s) done") {
					lastOut = detail
					hasOut = true
				}
			}
		}
		// Single source of truth: never record misleading heartbeat_stalled telemetry
		// once the main process has exited.
		if !heartbeat.MainExited && sig != HeartbeatPostExit && heartbeat.HasOutput && heartbeat.Idle >= runHeartbeatStalledThreshold {
			if stalledRecorded.CompareAndSwap(false, true) {
				recordRunEventForRoot(request.Dir, storage.CLIEventHeartbeatStalled, options.Version,
					fmt.Sprintf("stalled %.1fs on %s", heartbeat.Idle.Seconds(), lastOut))
			}
		} else {
			stalledRecorded.Store(false)
		}
		options.OnProgress(ProgressEvent{
			Kind:       ProgressHeartbeat,
			Argv:       append([]string(nil), heartbeat.Argv...),
			Elapsed:    heartbeat.Elapsed,
			Idle:       heartbeat.Idle,
			LastOutput: lastOut,
			HasOutput:  hasOut,
			Signal:     sig,
			MainExited: heartbeat.MainExited,
		})
	}
	return request
}
