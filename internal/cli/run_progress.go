package cli

import (
	"io"

	"github.com/ROM4n2/defensive-cli/v5/internal/output"
	"github.com/ROM4n2/defensive-cli/v5/internal/run"
)

func emitRunProgress(stderr io.Writer, heartbeats *output.HeartbeatReporter, event run.ProgressEvent) {
	switch event.Kind {
	case run.ProgressResumeSkipped:
		output.ProgressResumeSkipped(stderr, event.Completed, event.Total, event.ShardIDs)
	case run.ProgressShardPassed:
		// Suppress per-shard passed spam in non-TTY agent pipes.
		if heartbeats.Interactive {
			output.ProgressShardPassed(stderr, event.ShardID, event.Completed, event.Total)
		}
	case run.ProgressShardsCompleted:
		output.ProgressShardsCompleted(stderr, event.Completed, event.Total, event.ShardIDs)
	case run.ProgressShardsPending:
		output.ProgressShardsPending(stderr, event.ShardIDs)
	case run.ProgressHeartbeat:
		heartbeats.EmitEvent(stderr, toOutputHeartbeatEvent(event))
	}
}

func toOutputHeartbeatEvent(event run.ProgressEvent) output.HeartbeatEvent {
	return output.HeartbeatEvent{
		Argv:       event.Argv,
		Elapsed:    event.Elapsed,
		Idle:       event.Idle,
		LastOutput: event.LastOutput,
		HasOutput:  event.HasOutput,
		Signal:     mapHeartbeatSignal(event.Signal),
		MainExited: event.MainExited,
	}
}

func mapHeartbeatSignal(sig run.HeartbeatSignal) output.HeartbeatSignal {
	switch sig {
	case run.HeartbeatRoutine:
		return output.HeartbeatSignalRoutine
	case run.HeartbeatFailure:
		return output.HeartbeatSignalFailure
	case run.HeartbeatPostExit:
		return output.HeartbeatSignalPostExit
	case run.HeartbeatWithheld:
		return output.HeartbeatSignalWithheld
	default:
		return output.HeartbeatSignalAuto
	}
}
