// Package check orchestrates the check workflow: Stop, standalone acceptance,
// pre-commit/CI auditing, Python structure analysis and baseline/ratchet flows.
package check

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/gate"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

type Options struct {
	ExplicitCwd   string
	ClaudeHook    bool
	Mode          string
	Only          string
	EmitBaseline  bool
	RatchetGuard  bool
	StructureBase *string
	BudgetS       int
	Range         *string
	Version       string
}

const (
	StatusPass        = "pass"
	StatusClean       = "clean"
	StatusBlocked     = "blocked"
	StatusUnavailable = "unavailable"
)

type Result struct {
	ExitCode int
	Hook     bool
	Allowed  bool
	Retry    bool
	Status   string
	TreeHash string
	Reason           string
	Action           string
	Events           []Event
	ConfigUnknownKey bool
}

func errorResult(options Options, reason string, action string) Result {
	if options.ClaudeHook {
		action = "fix the gate input before continuing."
	}
	return Result{
		ExitCode: 1, Hook: options.ClaudeHook, Status: StatusUnavailable, Reason: reason, Action: action,
	}
}

func blockedResult(options Options, reason, action string, retry bool) Result {
	return Result{
		ExitCode: 1, Hook: options.ClaudeHook, Allowed: false, Retry: retry,
		Status: StatusBlocked, Reason: reason, Action: action,
	}
}

func Stop(options Options) Result {
	start := time.Now()
	repo := git.ResolveRepoContext(options.ExplicitCwd)
	root := repo.Root
	cfg, err := config.Load(root)
	if err != nil {
		var cfgErr *config.ConfigError
		unknownKey := errors.As(err, &cfgErr) && cfgErr.UnknownKey
		if unknownKey {
			recordCheckEventForRoot(root, storage.CLIEventConfigVersionMismatch, options.Version, cfgErr.Error())
		}
		var unsupported *config.UnsupportedError
		action := "fix .dfs.toml (run `dfs-cli inspect --schema` for valid keys) and re-run `dfs-cli check`."
		if errors.As(err, &unsupported) {
			action = config.CoverageGapAction
		}
		res := errorResult(options, err.Error(), action)
		res.ConfigUnknownKey = unknownKey
		return res
	}

	if !repo.InRepo || repo.GitDir == "" {
		return errorResult(options, "cannot resolve the git directory", "run this from inside a Git repository.")
	}
	gitDir := repo.GitDir
	defer func() {
		recordSlowCheck(gitDir, "stop", options.Version, time.Since(start))
	}()
	lock, err := storage.LockReceipt(gitDir)
	if err != nil {
		return errorResult(options, "receipt transaction unavailable — "+err.Error(), "wait for the run/check or fix Git directory permissions, then re-run `dfs-cli check`.")
	}
	defer lock.Close()
	if err := storage.RequireSettled(gitDir); err != nil {
		return errorResult(options, err.Error(), "re-run `dfs-cli run` to settle receipt evidence.")
	}
	rawEntries, ok := git.StatusEntries(root)
	if !ok {
		return errorResult(options, "git status failed in this worktree", "fix the input above and re-run `dfs-cli check`.")
	}
	gateEntries := make([]gate.Change, 0, len(rawEntries))
	for _, entry := range rawEntries {
		gateEntries = append(gateEntries, gate.Change{Code: entry.Code, Rel: entry.Rel})
	}
	filtered := gate.FilterPrivate(gateEntries)

	statePath := storage.StatePath(gitDir)
	previous := storage.Load(statePath)
	var (
		files, added, deleted int
		gateLines             []gate.Line
		treeHash              string
		hasTree, matches      bool
	)
	if len(filtered) > 0 {
		files, added, deleted = git.DiffNumStat(root, "HEAD")
		for _, entry := range filtered {
			if entry.Code != "??" {
				continue
			}
			path := filepath.Join(root, filepath.FromSlash(entry.Rel))
			info, statErr := os.Stat(path)
			if statErr != nil || !info.Mode().IsRegular() {
				continue
			}
			body, readErr := os.ReadFile(path)
			if readErr != nil {
				continue
			}
			files++
			added += gate.LineCount(strings.ToValidUTF8(string(body), "\uFFFD"))
		}

		addedRaw := git.AddedLinesWithEntries(root, "HEAD", rawEntries)
		gateLines = make([]gate.Line, 0, len(addedRaw))
		for _, line := range addedRaw {
			gateLines = append(gateLines, gate.Line{Rel: line.Rel, No: line.No, Text: line.Text})
		}

		treeHash, hasTree = git.WorktreeTreeHashForRoot(root)
		matches = hasTree && receipt.Matches(receipt.Proof{TreeHash: previous.TreeHash}, treeHash)
	}

	verdict := gate.Evaluate(gate.Input{
		Entries:         gateEntries,
		AddedLines:      gateLines,
		ProtectedPaths:  cfg.ProtectedPaths,
		SkipMarkers:     cfg.SkipMarkers,
		Files:           files,
		Lines:           added + deleted,
		HasTreeHash:     hasTree,
		TreeHash:        treeHash,
		ReceiptTree:     previous.TreeHash,
		EvidenceMatches: matches,
		FailCount:       previous.FailCount,
		MaxFiles:        cfg.MaxFiles,
		MaxChangedLines: cfg.MaxChangedLines,
		MaxStopFailures: cfg.MaxStopFailures,
	})

	if verdict.SaveState {
		record := previous
		record.FailCount = verdict.NextFailCount
		if saveErr := storage.Save(statePath, record); saveErr != nil {
			return errorResult(options, saveErr.Error(), "fix the input above and re-run `dfs-cli check`.")
		}
		return blockedResult(options, verdict.Reason, verdict.Action, verdict.Retry)
	}
	if verdict.Allow && verdict.NeedsReset {
		record := previous
		record.FailCount = 0
		if saveErr := storage.Save(statePath, record); saveErr != nil {
			return errorResult(options, saveErr.Error(), "fix the input above and re-run `dfs-cli check`.")
		}
	}
	status := StatusPass
	if verdict.Basis == gate.BasisClean {
		status = StatusClean
	}
	if status == StatusPass && (previous.Source == "" || len(previous.Command) == 0) {
		recordCheckEventWithSeverity(
			gitDir, storage.CLIEventSeverityWarn, storage.CLIEventReceiptDegraded, options.Version,
			"legacy or incomplete receipt missing source/command; re-run dfs-cli run",
		)
	}
	result := Result{ExitCode: 0, Hook: options.ClaudeHook, Allowed: true, Status: status}
	if status == StatusPass {
		result.TreeHash = treeHash
	}
	return result
}

type AcceptanceResult struct {
	ExitCode         int
	Pass             string
	Reason           string
	Action           string
	ConfigUnknownKey bool
}

func acceptanceError(reason, action string) AcceptanceResult {
	return AcceptanceResult{ExitCode: 1, Reason: reason, Action: action}
}

// RequireAcceptance verifies the current worktree has a local acceptance receipt bound to it.
func RequireAcceptance(options Options) AcceptanceResult {
	repo := git.ResolveRepoContext(options.ExplicitCwd)
	root := repo.Root
	cfg, err := config.Load(root)
	if err != nil {
		var cfgErr *config.ConfigError
		unknownKey := errors.As(err, &cfgErr) && cfgErr.UnknownKey
		if unknownKey {
			recordCheckEventForRoot(root, storage.CLIEventConfigVersionMismatch, options.Version, cfgErr.Error())
		}
		action := "fix .dfs.toml (run `dfs-cli inspect --schema` for valid keys) and re-run `dfs-cli check`."
		var unsupported *config.UnsupportedError
		if errors.As(err, &unsupported) {
			action = config.CoverageGapAction
		}
		res := acceptanceError(err.Error(), action)
		res.ConfigUnknownKey = unknownKey
		return res
	}
	if len(cfg.AcceptanceCommand) == 0 {
		return acceptanceError(
			"no repository acceptance command is configured.",
			"configure `[tests] acceptance_command` in .dfs.toml.",
		)
	}
	if !repo.InRepo || repo.GitDir == "" {
		return acceptanceError("cannot resolve the git directory", "run this from inside a Git repository.")
	}
	gitDir := repo.GitDir
	lock, err := storage.LockReceipt(gitDir)
	if err != nil {
		return acceptanceError("receipt transaction unavailable — "+err.Error(), "wait for the run/check or fix Git directory permissions, then re-run `dfs-cli check`.")
	}
	defer lock.Close()
	if err := storage.RequireSettled(gitDir); err != nil {
		return acceptanceError(err.Error(), "re-run `dfs-cli run` to settle receipt evidence.")
	}
	treeHash, ok := git.WorktreeTreeHashForRoot(root)
	if !ok {
		return acceptanceError("cannot compute the worktree tree hash", "fix the input above and re-run `dfs-cli check`.")
	}
	statePath := storage.StatePath(gitDir)
	previous := storage.Load(statePath)
	expected := receipt.AcceptanceKey(treeHash, cfg.AcceptanceCommand)
	if previous.AcceptanceKey != expected {
		return acceptanceError(
			"no acceptance receipt matches this worktree.",
			"run `dfs-cli run --acceptance` to execute the repository's acceptance command.",
		)
	}
	return AcceptanceResult{
		ExitCode: 0,
		Pass:     fmt.Sprintf("[PASS] acceptance: current worktree %s has a local acceptance receipt.", treeHash[:10]),
	}
}
