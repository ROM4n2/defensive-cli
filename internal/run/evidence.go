package run

import (
	"github.com/ROM4n2/defensive-cli/v5/internal/engine"
	"github.com/ROM4n2/defensive-cli/v5/internal/process"
)

// runEvidence interprets raw output from the executed command, not the
// configured default engine or the presentation stream.
func runEvidence(results []process.Result) string {
	goRuns, goPassed := 0, 0
	failed := false
	for _, proc := range results {
		failed = failed || proc.ExitCode != 0
	}
	for _, proc := range results {
		if engine.IsGoTest(proc.Argv) {
			if failed {
				// Preserve actual module failures, not a zero-pass label.
				continue
			}
			goRuns++
			evidence := engine.NativeGoEvidence(proc.Stdout)
			if !evidence.Valid {
				return engine.NoCompleteGoEvidenceReason
			}
			goPassed += evidence.Passed
			continue
		}
		if engine.IsNodeTest(proc.Argv) {
			if proc.ExitCode == 0 && engine.NodePositiveEvidence(proc.Stdout) == 0 {
				return "node test runner reported no proven passing tests (use the spec or tap reporter)"
			}
			continue
		}
		if proc.ExitCode == 0 && engine.PytestCollectOnly(proc.Argv) {
			return "pytest collection-only command did not execute tests"
		}
		if reason := engine.EmptyRunReason(engine.For(proc.Argv), proc.Stdout+proc.Stderr); reason != "" {
			return reason
		}
	}
	if !failed && goRuns > 0 && goPassed == 0 {
		return engine.NoPositiveEvidenceReason
	}
	return ""
}

func displayStdout(proc process.Result) string {
	if engine.IsGoTest(proc.Argv) {
		return engine.GoDisplayOutput(proc.Argv, proc.Stdout, proc.ExitCode == 0 && proc.Outcome == process.OutcomeCompleted)
	}
	return proc.Stdout
}

func resultOutput(proc process.Result) string {
	return displayStdout(proc) + proc.Stderr
}

// Resume accepts at least one actual test pass across the entire suite,
// including trusted earlier shards. A zero-test package is not checkpointed;
// malformed native evidence is never excused by another package's success.
func shardPositiveEvidence(engineName string, proc process.Result) int {
	if engine.IsGoTest(proc.Argv) {
		return engine.NativeGoEvidence(proc.Stdout).Passed
	}
	return engine.PositiveCount(engineName, proc.Stdout+proc.Stderr)
}

func resumeEmptyReason(engineName, output string, results []shardResult, positive, exitCode int) string {
	if engineName == "go" && exitCode == 0 {
		for _, item := range results {
			if !engine.NativeGoEvidence(item.Proc.Stdout).Valid {
				return engine.NoCompleteGoEvidenceReason
			}
		}
	}
	if positive > 0 {
		return ""
	}
	if reason := engine.EmptyRunReason(engineName, output); reason != "" {
		return reason
	}
	if exitCode == 0 {
		return engine.NoPositiveEvidenceReason
	}
	return ""
}
