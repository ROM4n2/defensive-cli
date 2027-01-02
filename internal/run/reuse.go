package run

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/engine"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/process"
	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/reuse"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

var goEnvKeys = []string{
	"GOROOT", "GOTOOLDIR", "GOVERSION", "GOOS", "GOARCH", "GOFLAGS",
	"GOEXPERIMENT", "GOWORK", "CGO_ENABLED", "CC", "CXX", "GOENV", "GOMODCACHE",
}

func runWithLocalReuse(ctx context.Context, root string, cfg config.Config, plan testplan.Plan, initialTree string, timeout time.Duration, deadline time.Time, invocations []invocation, options Options) (Result, bool) {
	hasGoMod := hasGoProjectRoot(root)
	if !reuse.GoReuseEligible(cfg.ReuseFull, cfg.Resume, engine.For(plan.Argv), plan.Argv, hasGoMod) {
		return Result{}, false
	}
	if reuse.DisabledByCI(os.Environ()) {
		return Result{}, false
	}
	freshInvocations := make([]invocation, 0, len(invocations))
	candidates := make([]reuse.Candidate, 0, len(invocations))
	for _, inv := range invocations {
		argv := engine.TestCommand(reuse.FreshGoCommand(inv.Argv))
		freshInvocations = append(freshInvocations, invocation{Argv: argv, Label: inv.Label})
		candidates = append(candidates, reuse.Candidate{Argv: argv, Label: inv.Label})
	}
	probeEnd := time.Now().Add(3 * time.Second)
	if !deadline.IsZero() && deadline.Before(probeEnd) {
		probeEnd = deadline
	}
	probeStart := time.Now()
	tools, ok := probeGoInputsWithSession(root, freshInvocations, probeEnd, options.snapshot)
	options.stats.addProbe(probeStart)
	if !ok {
		return Result{}, false
	}
	fingerprint := reuse.Fingerprint(candidates, tools, os.Environ())
	if fingerprint == "" {
		return Result{}, false
	}
	gitDir, ok := options.resolvedGitDir(root)
	if !ok {
		return Result{}, false
	}
	cachePath := storage.LastPassPath(gitDir)
	if stored, loaded := storage.LoadLastPass(cachePath); loaded && !options.Fresh {
		candidate := reuse.LastPass{
			Schema: stored.Schema, Tree: stored.Tree, Fingerprint: stored.Fingerprint, VerifiedAt: stored.VerifiedAt,
		}
		if timestamp, valid := reuse.LastPassTimestamp(candidate, initialTree, fingerprint); valid {
			currentTree, treeOK := timedWorktreeTreeHashWithSession(options.stats, root, options.snapshot)
			if !treeOK {
				result := blockedWithTail(
					"", "run: cannot compute the worktree tree hash.",
					"check that `git add -A` / `git write-tree` work in this repo.",
				)
				return result, true
			}
			if currentTree == stored.Tree {
				if _, failure := recordPassEvidenceWithGitDir(gitDir, root, "", receipt.PassEvidence{
					TreeHash:       stored.Tree,
					Target:         "all",
					VerifiedAt:     timestamp,
					Source:         receipt.ProvenanceReused,
					Runner:         "go",
					Command:        plan.Argv,
					SkippedModules: options.skippedModules,
				}); failure != nil {
					return *failure, true
				}
				return Result{
					ExitCode: 0, Kind: KindReused, Scope: "all", TreeHash: stored.Tree,
					Source: receipt.ProvenanceReused, Runner: "go",
					SkippedModules: options.skippedModules,
				}, true
			}
		}
	}
	cacheUsable := storage.DiscardLastPass(cachePath)
	results, failure := executeInvocations(ctx, root, freshInvocations, timeout, deadline, options)
	if failure != nil {
		return *failure, true
	}
	combined, exitCode, failedModules := aggregateResults(results, freshInvocations)
	emptyReason := runEvidence(results)
	if emptyReason != "" {
		result := blockedWithTail(
			combined,
			fmt.Sprintf("run: zero test cases executed — %s.", emptyReason),
			"point the target at real tests; an empty run is not a pass.",
		)
		return result, true
	}
	if exitCode != 0 {
		reason := fmt.Sprintf("run: `%s` exited %d.", strings.Join(freshInvocations[0].Argv, " "), exitCode)
		if len(failedModules) > 0 {
			reason = fmt.Sprintf("run: go test failed in module(s): %s (exit %d).", strings.Join(failedModules, ", "), exitCode)
		}
		result := blockedWithTail(combined, reason, "fix the failure above, then re-run `dfs-cli run`.")
		return result, true
	}
	finalTree, treeOK := timedWorktreeTreeHashWithSession(options.stats, root, options.snapshot)
	if !treeOK {
		result := blockedWithTail(
			combined,
			"run: cannot compute the worktree tree hash.",
			"check that `git add -A` / `git write-tree` work in this repo.",
		)
		return result, true
	}
	if finalTree != initialTree {
		result := changedTreeResult(
			combined,
			"run: worktree changed while tests were running; no new receipt was issued.",
			"stop concurrent edits or tracked output writes, then re-run `dfs-cli run`.",
		)
		return result, true
	}
	record, failure := recordPassEvidenceWithGitDir(gitDir, root, combined, receipt.PassEvidence{
		TreeHash:       initialTree,
		Target:         "all",
		VerifiedAt:     nowUTC(),
		Source:         receipt.ProvenanceExecuted,
		Runner:         "go",
		Command:        plan.Argv,
		SkippedModules: options.skippedModules,
	})
	if failure != nil {
		return *failure, true
	}
	if cacheUsable {
		postEnd := time.Now().Add(3 * time.Second)
		if !deadline.IsZero() && deadline.Before(postEnd) {
			postEnd = deadline
		}
		postStart := time.Now()
		postTools, postOK := probeGoInputsWithSession(root, freshInvocations, postEnd, options.snapshot)
		options.stats.addProbe(postStart)
		if postOK && reuse.Fingerprint(candidates, postTools, os.Environ()) == fingerprint {
			_ = storage.SaveLastPass(cachePath, storage.LastPassRecord{
				Schema: reuse.LastPassSchema, Tree: initialTree, Fingerprint: fingerprint, VerifiedAt: record.VerifiedAt,
			})
		}
	}
	return Result{
		ExitCode: 0, Kind: KindVerified, Tail: combined, Scope: "all", TreeHash: initialTree,
		Source: receipt.ProvenanceExecuted, Runner: "go",
		SkippedModules: options.skippedModules,
	}, true
}

func overrideEnv(env []string, overrides map[string]string) []string {
	filtered := make([]string, 0, len(env)+len(overrides))
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if _, exists := overrides[name]; exists {
			continue
		}
		filtered = append(filtered, entry)
	}
	names := make([]string, 0, len(overrides))
	for name := range overrides {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		filtered = append(filtered, name+"="+overrides[name])
	}
	return filtered
}

func runJSONProbe(executable string, args []string, directory string, end time.Time) (map[string]any, bool) {
	remaining := time.Until(end)
	if remaining <= 0 {
		return nil, false
	}
	env := overrideEnv(os.Environ(), map[string]string{"GOPROXY": "off", "GOSUMDB": "off"})
	proc, err := process.Run(context.Background(), process.Request{
		Argv: append([]string{executable}, args...), Dir: directory, Env: env, Timeout: remaining,
	})
	if err != nil || proc.Outcome != process.OutcomeCompleted || proc.ExitCode != 0 || proc.CleanupError != nil {
		return nil, false
	}
	if len(proc.Stdout) > 128*1024 {
		return nil, false
	}
	var decoded any
	if err := json.Unmarshal([]byte(proc.Stdout), &decoded); err != nil {
		return nil, false
	}
	object, ok := decoded.(map[string]any)
	if !ok {
		return nil, false
	}
	return object, true
}

func fileIdentity(path string) ([]any, bool) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, false
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return nil, false
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	return []any{resolved, info.Size(), info.ModTime().UnixNano(), fileCtime(info)}, true
}

func localReplaceManifests(directory string, module map[string]any) ([]string, bool) {
	paths := []string{filepath.Join(directory, "go.mod")}
	raw, exists := module["Replace"]
	if !exists || raw == nil {
		return paths, true
	}
	replacements, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	for _, item := range replacements {
		entry, ok := item.(map[string]any)
		if !ok {
			return nil, false
		}
		newRaw, ok := entry["New"]
		if !ok {
			return nil, false
		}
		newMap, ok := newRaw.(map[string]any)
		if !ok {
			return nil, false
		}
		versionRaw, hasVersion := newMap["Version"]
		local := !hasVersion || versionRaw == nil
		if hasVersion {
			switch typed := versionRaw.(type) {
			case string:
				local = typed == ""
			case bool:
				local = !typed
			case float64:
				local = typed == 0
			default:
				local = false
			}
		}
		if !local {
			continue
		}
		pathRaw, ok := newMap["Path"].(string)
		if !ok {
			return nil, false
		}
		replaced := pathRaw
		if !filepath.IsAbs(replaced) {
			replaced = filepath.Join(directory, filepath.FromSlash(pathRaw))
		}
		paths = append(paths, filepath.Join(replaced, "go.mod"))
	}
	return paths, true
}

func validateManifests(root, moduleRoot string, modulePaths []string) ([]string, bool) {
	paths := append([]string(nil), modulePaths...)
	for _, path := range modulePaths {
		sum := filepath.Join(filepath.Dir(path), "go.sum")
		if _, err := os.Lstat(sum); err == nil {
			paths = append(paths, sum)
		}
	}
	names := map[string]bool{}
	for _, path := range paths {
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, false
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, false
		}
		resolved, err = filepath.Abs(resolved)
		if err != nil {
			return nil, false
		}
		rel, err := filepath.Rel(root, resolved)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return nil, false
		}
		names[filepath.ToSlash(rel)] = true
	}
	result := make([]string, 0, len(names))
	for name := range names {
		result = append(result, name)
	}
	sort.Strings(result)
	return result, true
}

func probeGoInputs(root string, invocations []invocation, end time.Time) ([]any, bool) {
	return probeGoInputsWithSession(root, invocations, end, nil)
}

func probeGoInputsWithSession(root string, invocations []invocation, end time.Time, session *git.WorktreeSnapshotSession) ([]any, bool) {
	return probeGoInputsWithSessionAndWork(root, invocations, end, session, nil)
}

func probeGoInputsWithSessionAndWork(root string, invocations []invocation, end time.Time, session *git.WorktreeSnapshotSession, ws *validatedGoWork) ([]any, bool) {
	if len(invocations) == 0 {
		return nil, false
	}
	executable, err := exec.LookPath(invocations[0].Argv[0])
	if err != nil {
		return nil, false
	}
	executablePath, err := filepath.Abs(executable)
	if err != nil {
		return nil, false
	}
	executableIdentity, ok := fileIdentity(executablePath)
	if !ok {
		return nil, false
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, false
	}
	resolvedRoot, err = filepath.Abs(resolvedRoot)
	if err != nil {
		return nil, false
	}
	goWorkMode, _ := config.GoWorkEnvState(resolvedRoot)
	if goWorkMode == config.GoWorkModeCustom {
		return nil, false
	}
	wsActive := goWorkMode != config.GoWorkModeOff && config.HasValidGoWork(resolvedRoot)
	var wsFingerprint any
	names := map[string]bool{}
	if wsActive {
		if ws == nil {
			var reason string
			var canceled bool
			ws, reason, canceled = validateGoWorkForModulesCtx(context.Background(), resolvedRoot, time.Until(end), moduleDirsFromLabels(resolvedRoot, moduleLabelsFromInvocations(invocations)))
			if canceled || reason != "" || ws == nil {
				return nil, false
			}
		}
		var wsVisible []string
		wsFingerprint, wsVisible, ok = goWorkFingerprintData(ws, goWorkMode)
		if !ok {
			return nil, false
		}
		for _, name := range wsVisible {
			names[name] = true
		}
	}
	probes := make([]any, 0, len(invocations))
	for _, inv := range invocations {
		directory := resolvedRoot
		if inv.Label != "" {
			directory = filepath.Join(resolvedRoot, filepath.FromSlash(inv.Label))
		}
		envProbe, ok := runJSONProbe(executablePath, append([]string{"env", "-json"}, goEnvKeys...), directory, end)
		if !ok {
			return nil, false
		}
		for _, key := range goEnvKeys {
			if _, exists := envProbe[key]; !exists {
				return nil, false
			}
		}
		goflags, ok := envProbe["GOFLAGS"].(string)
		if !ok || goflags != "" {
			return nil, false
		}
		gowork, ok := envProbe["GOWORK"].(string)
		if !ok {
			return nil, false
		}
		if wsActive {
			if !config.SameResolvedPath(gowork, filepath.Join(resolvedRoot, "go.work")) {
				return nil, false
			}
		} else if gowork != "" && !strings.EqualFold(gowork, "off") {
			return nil, false
		}
		gotooldir, ok := envProbe["GOTOOLDIR"].(string)
		if !ok {
			return nil, false
		}
		goModPath := filepath.Join(directory, "go.mod")
		var modulePaths []string
		if hasGoModReplaceDirective(goModPath) {
			module, ok := runJSONProbe(executablePath, []string{"mod", "edit", "-json"}, directory, end)
			if !ok || len(module) == 0 {
				return nil, false
			}
			modulePaths, ok = localReplaceManifests(directory, module)
			if !ok {
				return nil, false
			}
		} else {
			modulePaths = []string{goModPath}
		}
		visible, ok := validateManifests(resolvedRoot, directory, modulePaths)
		if !ok || len(visible) == 0 {
			return nil, false
		}
		for _, name := range visible {
			names[name] = true
		}
		suffix := ""
		if runtime.GOOS == "windows" {
			suffix = ".exe"
		}
		compilerIdentity, ok := fileIdentity(filepath.Join(gotooldir, "compile"+suffix))
		if !ok {
			return nil, false
		}
		probes = append(probes, []any{inv.Label, envProbe, compilerIdentity})
	}
	visibleNames := make([]string, 0, len(names))
	for name := range names {
		visibleNames = append(visibleNames, name)
	}
	sort.Strings(visibleNames)
	if len(visibleNames) == 0 {
		return nil, false
	}
	if vis, ok := session.HasVisibleFiles(visibleNames); ok {
		if !vis {
			return nil, false
		}
	} else if !git.VisibleFiles(resolvedRoot, visibleNames) {
		return nil, false
	}
	if wsActive {
		return []any{executableIdentity, probes, wsFingerprint}, true
	}
	return []any{executableIdentity, probes}, true
}
