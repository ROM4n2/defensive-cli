package cli

import (
	"github.com/ROM4n2/defensive-cli/internal/output"
	"github.com/ROM4n2/defensive-cli/internal/run"
)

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
