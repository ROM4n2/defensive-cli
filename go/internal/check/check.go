// Package check orchestrates the check workflow. PR1 supports only the Stop gate;
// every other mode is rejected by cli with an explicit coverage gap.
package check

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/ROM4n2/defensive-cli/go/internal/config"
	"github.com/ROM4n2/defensive-cli/go/internal/gate"
	"github.com/ROM4n2/defensive-cli/go/internal/git"
	"github.com/ROM4n2/defensive-cli/go/internal/receipt"
	"github.com/ROM4n2/defensive-cli/go/internal/storage"
)

type Options struct {
	ExplicitCwd string
	ClaudeHook  bool
}

type Result struct {
	ExitCode int
	Hook     bool
	Allowed  bool
	Retry    bool
	Reason   string
	Action   string
}

func errorResult(options Options, reason string, action string) Result {
	if options.ClaudeHook {
		action = "fix the gate input before continuing."
	}
	return Result{ExitCode: 1, Hook: options.ClaudeHook, Reason: reason, Action: action}
}

func blockedResult(options Options, reason, action string, retry bool) Result {
	return Result{
		ExitCode: 1, Hook: options.ClaudeHook, Allowed: false, Retry: retry, Reason: reason, Action: action,
	}
}

func Stop(options Options) Result {
	root := git.ResolveRoot(options.ExplicitCwd)
	cfg, err := config.Load(root)
	if err != nil {
		var unsupported *config.UnsupportedError
		action := "fix the input above and re-run `dfs-cli check`."
		if errors.As(err, &unsupported) {
			action = config.CoverageGapAction
		}
		return errorResult(options, err.Error(), action)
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

	files, added, deleted := git.DiffNumStat(root, "HEAD")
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

	addedRaw := git.AddedLines(root, "HEAD")
	gateLines := make([]gate.Line, 0, len(addedRaw))
	for _, line := range addedRaw {
		gateLines = append(gateLines, gate.Line{Rel: line.Rel, No: line.No, Text: line.Text})
	}

	treeHash, hasTree := git.WorktreeTreeHash(root)
	gitDir, hasDir := git.Dir(root)
	statePath := ""
	if hasDir {
		statePath = storage.StatePath(gitDir)
	}
	previous := storage.Load(statePath)
	matches := hasTree && receipt.Matches(receipt.Proof{TreeHash: previous.TreeHash}, treeHash)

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
		record := storage.Record{
			TreeHash: previous.TreeHash, Target: previous.Target, VerifiedAt: previous.VerifiedAt,
			FailCount: verdict.NextFailCount, AcceptanceKey: previous.AcceptanceKey,
		}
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
	return Result{ExitCode: 0, Hook: options.ClaudeHook, Allowed: true}
}
