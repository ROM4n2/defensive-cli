// Package run orchestrates the run workflow: resolve config/scope, snapshot, execute
// the engine, classify the outcome through receipt rules and persist the decision.
package run

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/go/internal/config"
	"github.com/ROM4n2/defensive-cli/go/internal/engine"
	"github.com/ROM4n2/defensive-cli/go/internal/git"
	"github.com/ROM4n2/defensive-cli/go/internal/process"
	"github.com/ROM4n2/defensive-cli/go/internal/receipt"
	"github.com/ROM4n2/defensive-cli/go/internal/storage"
	"github.com/ROM4n2/defensive-cli/go/internal/testplan"
)

type Options struct {
	Context     context.Context
	ExplicitCwd string
	Target      *string
	Timeout     time.Duration
}

type Kind int

const (
	KindVerified Kind = iota
	KindTargeted
	KindBlocked
)

type Result struct {
	ExitCode int
	Kind     Kind
	Tail     string
	Scope    string
	TreeHash string
	Reason   string
	Action   string
}

func blocked(reason, action string) Result {
	return Result{ExitCode: 1, Kind: KindBlocked, Reason: reason, Action: action}
}

func blockedWithTail(tail, reason, action string) Result {
	result := blocked(reason, action)
	result.Tail = tail
	return result
}

func resolveRoot(explicit string) string {
	return git.ResolveRoot(explicit)
}

func nowUTC() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05+00:00")
}

func formatTimeout(duration time.Duration) string {
	if duration > 0 && duration%time.Second == 0 {
		return fmt.Sprintf("%ds", int(duration/time.Second))
	}
	return duration.String()
}

func Run(options Options) Result {
	root := resolveRoot(options.ExplicitCwd)
	cfg, err := config.Load(root)
	if err != nil {
		var unsupported *config.UnsupportedError
		action := "fix .dfs.toml so it parses, then re-run `dfs-cli run`."
		if errors.As(err, &unsupported) {
			action = config.CoverageGapAction
		}
		return blocked("run: "+err.Error(), action)
	}

	base := root
	if options.ExplicitCwd != "" {
		base = testplan.TargetBase(options.ExplicitCwd, root)
	}

	var plan testplan.Plan
	targeted := false
	if options.Target != nil {
		label, targetErr := testplan.ValidateTarget(root, *options.Target, base)
		if targetErr != nil {
			var typed *testplan.TargetError
			if errors.As(targetErr, &typed) {
				return blocked("run: "+typed.Message, typed.Hint)
			}
			return blocked("run: "+targetErr.Error(), "pass a path that exists in the repo.")
		}
		plan = testplan.TargetPlan(cfg.TestCommand, label)
		targeted = true
	} else {
		entries, ok := git.StatusEntries(root)
		if !ok {
			entries = nil
		}
		changes := make([]testplan.Change, 0, len(entries))
		for _, entry := range entries {
			changes = append(changes, testplan.Change{Code: entry.Code, Rel: entry.Rel})
		}
		engineName := engine.For(cfg.TestCommand)
		derived := testplan.ChangedTests(changes, engineName, func(rel string) bool {
			info, statErr := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
			return statErr == nil && info.Mode().IsRegular()
		})
		plan = testplan.BarePlan(cfg.TestCommand, derived)
	}

	initialTree, ok := git.WorktreeTreeHash(root)
	if !ok {
		return blocked(
			"run: cannot compute the worktree tree hash.",
			"check that `git add -A` / `git write-tree` work in this repo.",
		)
	}

	env := engine.SpawnEnv(root, plan.Argv, os.Environ())
	ctx := options.Context
	if ctx == nil {
		ctx = context.Background()
	}
	proc, startErr := process.Run(ctx, process.Request{
		Argv: plan.Argv, Dir: root, Env: env, Timeout: options.Timeout,
	})
	if startErr != nil {
		var typed *process.StartError
		if errors.As(startErr, &typed) && typed.NotFound {
			return blocked(
				fmt.Sprintf("run: test engine '%s' is not on PATH", typed.Argv0),
				"install it, or fix the configured command in .dfs.toml.",
			)
		}
		return blocked(
			"run: could not start the test engine — "+startErr.Error(),
			"fix the configured command in .dfs.toml and re-run.",
		)
	}

	combined := proc.Stdout + proc.Stderr
	if proc.Outcome == process.OutcomeTimedOut {
		reason := "run: soft timeout."
		if options.Timeout > 0 {
			reason = fmt.Sprintf("run: soft timeout after %s.", formatTimeout(options.Timeout))
		}
		if proc.CleanupError != nil {
			reason += " Process-tree cleanup incomplete: " + proc.CleanupError.Error() + "."
		}
		return blockedWithTail(
			combined,
			reason,
			"raise `[tests].run_timeout_s`, use a narrower target or `fast_command`, then re-run `dfs-cli run`.",
		)
	}
	if proc.Outcome == process.OutcomeCanceled {
		reason := "run: canceled; no new receipt was issued."
		if proc.CleanupError != nil {
			reason += " Process-tree cleanup incomplete: " + proc.CleanupError.Error() + "."
		}
		return blockedWithTail(combined, reason, "re-run `dfs-cli run` when ready.")
	}
	if proc.CleanupError != nil {
		return blockedWithTail(
			combined,
			"run: process-tree cleanup incomplete — "+proc.CleanupError.Error()+".",
			"check for leftover test processes, then re-run `dfs-cli run`.",
		)
	}
	emptyReason := engine.EmptyRunReason(engine.For(cfg.TestCommand), combined)
	invocation := "dfs-cli run"
	if plan.Label != "all" {
		invocation += " " + plan.Label
	}

	if emptyReason != "" {
		return blockedWithTail(
			combined,
			fmt.Sprintf("run: zero test cases executed — %s.", emptyReason),
			"point the target at real tests; an empty run is not a pass.",
		)
	}
	if proc.ExitCode != 0 {
		return blockedWithTail(
			combined,
			fmt.Sprintf("run: `%s` exited %d.", strings.Join(plan.Argv, " "), proc.ExitCode),
			fmt.Sprintf("fix the failure above, then re-run `%s`.", invocation),
		)
	}

	finalTree, ok := git.WorktreeTreeHash(root)
	if !ok {
		return blockedWithTail(
			combined,
			"run: cannot compute the worktree tree hash.",
			"check that `git add -A` / `git write-tree` work in this repo.",
		)
	}

	verdict := receipt.Decide(0, "", targeted, initialTree, finalTree)
	switch verdict.Kind {
	case receipt.VerdictTreeChanged:
		return blockedWithTail(
			combined,
			"run: worktree changed while tests were running; no new receipt was issued.",
			fmt.Sprintf("stop concurrent edits or tracked output writes, then re-run `%s`.", invocation),
		)
	case receipt.VerdictTargetedPass:
		return Result{
			ExitCode: 0, Kind: KindTargeted, Tail: combined, Scope: plan.Label, TreeHash: initialTree,
		}
	case receipt.VerdictRecordPass:
		gitDir, ok := git.Dir(root)
		if !ok {
			return blockedWithTail(
				combined, "run: cannot resolve the git directory.", "run this from inside a Git repository.",
			)
		}
		statePath := storage.StatePath(gitDir)
		previous := storage.Load(statePath)
		proof := receipt.NewPass(initialTree, plan.Label, nowUTC(), "", previous.AcceptanceKey)
		record := storage.Record{
			TreeHash: proof.TreeHash, Target: proof.Target, VerifiedAt: proof.VerifiedAt,
			FailCount: proof.FailCount, AcceptanceKey: proof.AcceptanceKey,
		}
		if saveErr := storage.Save(statePath, record); saveErr != nil {
			return blockedWithTail(
				combined,
				"run: could not save the receipt — "+saveErr.Error(),
				"check permissions on the Git directory, then re-run `dfs-cli run`.",
			)
		}
		return Result{
			ExitCode: 0, Kind: KindVerified, Tail: combined, Scope: plan.Label, TreeHash: initialTree,
		}
	default:
		return blockedWithTail(combined, "run: unexpected receipt verdict.", "re-run `dfs-cli run`.")
	}
}
