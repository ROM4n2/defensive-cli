// execution.go owns the execution domain of the run workflow: what one planned
// invocation is, how invocations execute against the process layer, and how
// their outputs aggregate into a single tail.
package run

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/engine"
	"github.com/ROM4n2/defensive-cli/v5/internal/process"
)

type invocation struct {
	Argv  []string
	Label string
}

func executeInvocations(ctx context.Context, root string, invocations []invocation, timeout time.Duration, deadline time.Time, options Options) ([]process.Result, *Result) {
	results := make([]process.Result, 0, len(invocations))
	for _, inv := range invocations {
		requestTimeout := time.Duration(0)
		if timeout > 0 {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				result := timeoutBlocked(combineResults(results, invocations), timeout, nil)
				return nil, &result
			}
			requestTimeout = remaining
		}
		argv := scopeRecoveryTestCommand(options, inv.Argv)
		env := engine.SpawnEnv(root, argv, options.baseEnv())
		request := withHeartbeat(process.Request{
			Argv: argv, Dir: root, Env: env, Timeout: requestTimeout,
		}, options, argv)
		proc, startErr := timedProcessRun(ctx, options.stats, request, false)
		if startErr != nil {
			var typed *process.StartError
			if errors.As(startErr, &typed) && typed.NotFound {
				result := blocked(
					fmt.Sprintf("run: test engine '%s' is not on PATH", typed.Argv0),
					"install it, or fix the configured command in .dfs.toml.",
				)
				return nil, &result
			}
			result := blocked(
				"run: could not start the test engine — "+startErr.Error(),
				"fix the configured command in .dfs.toml and re-run.",
			)
			return nil, &result
		}
		if proc.Outcome == process.OutcomeTimedOut {
			recordCleanupIncomplete(root, options.Version, proc.CleanupError)
			result := timeoutBlocked(combineResults(append(results, proc), invocations), timeout, proc.CleanupError)
			return nil, &result
		}
		if proc.Outcome == process.OutcomeCanceled {
			reason := "run: canceled; no new receipt was issued."
			if proc.CleanupError != nil {
				recordCleanupIncomplete(root, options.Version, proc.CleanupError)
				reason += " Process-tree cleanup incomplete: " + proc.CleanupError.Error() + "."
			}
			result := blockedWithTail(combineResults(append(results, proc), invocations), reason, "re-run `dfs-cli run` when ready.")
			return nil, &result
		}
		if proc.CleanupError != nil {
			recordCleanupIncomplete(root, options.Version, proc.CleanupError)
			result := blockedWithTail(
				combineResults(append(results, proc), invocations),
				"run: process-tree cleanup incomplete — "+proc.CleanupError.Error()+".",
				"check for leftover test processes, then re-run `dfs-cli run`.",
			)
			return nil, &result
		}
		if failure := scopeRecoveryCacheFailure(options, proc); failure != nil {
			return nil, failure
		}
		results = append(results, proc)
	}
	return results, nil
}

func timeoutBlocked(combined string, timeout time.Duration, cleanupErr error) Result {
	reason := "run: soft timeout."
	if timeout > 0 {
		reason = fmt.Sprintf("run: soft timeout after %s.", formatTimeout(timeout))
	}
	if cleanupErr != nil {
		reason += " Process-tree cleanup incomplete: " + cleanupErr.Error() + "."
	}
	return blockedWithTail(
		combined,
		reason,
		"raise `[tests].run_timeout_s`, use a narrower target or `fast_command`, then re-run `dfs-cli run`.",
	)
}

func combineResults(results []process.Result, invocations []invocation) string {
	if len(results) == 0 {
		return ""
	}
	if len(invocations) == 1 && len(results) == 1 {
		return resultOutput(results[0])
	}
	order := make([]int, len(results))
	for index := range order {
		order[index] = index
	}
	return renderModuleOutputs(results, invocations, order)
}

func aggregateResults(results []process.Result, invocations []invocation) (string, int, []string) {
	if len(results) == 1 && len(invocations) == 1 {
		return resultOutput(results[0]), results[0].ExitCode, nil
	}
	passing := make([]int, 0, len(results))
	failing := make([]int, 0)
	failedModules := make([]string, 0)
	exitCode := 0
	for index, proc := range results {
		if proc.ExitCode != 0 {
			failing = append(failing, index)
			failedModules = append(failedModules, moduleLabel(invocations, index))
			if exitCode == 0 {
				exitCode = proc.ExitCode
			}
		} else {
			passing = append(passing, index)
		}
	}
	order := append(passing, failing...)
	return renderModuleOutputs(results, invocations, order), exitCode, failedModules
}

func renderModuleOutputs(results []process.Result, invocations []invocation, order []int) string {
	var stdout strings.Builder
	var stderr strings.Builder
	for _, index := range order {
		proc := results[index]
		header := fmt.Sprintf("== go module %s ==\n", moduleLabel(invocations, index))
		stdout.WriteString(header)
		stdout.WriteString(displayStdout(proc))
		if proc.Stderr != "" {
			stderr.WriteString(header)
			stderr.WriteString(proc.Stderr)
		}
	}
	return stdout.String() + stderr.String()
}

func moduleLabel(invocations []invocation, index int) string {
	if index < len(invocations) && invocations[index].Label != "" {
		return invocations[index].Label
	}
	return "."
}
