package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/process"
	"github.com/ROM4n2/defensive-cli/v5/internal/reuse"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func prepareScratchGoWork(ctx context.Context, ws *validatedGoWork, scratchDir string) (string, string, bool) {
	scratchWork := filepath.Join(scratchDir, "go.work")
	initial := ""
	if ws.Go != "" {
		initial = "go " + ws.Go + "\n"
	}
	if err := os.WriteFile(scratchWork, []byte(initial), 0o600); err != nil {
		return "", "cannot create scratch go.work", false
	}
	argv := []string{"go", "work", "edit"}
	if ws.Go != "" {
		argv = append(argv, "-go="+ws.Go)
	}
	if ws.Toolchain != "" {
		argv = append(argv, "-toolchain="+ws.Toolchain)
	}
	for _, g := range ws.Godebug {
		argv = append(argv, "-godebug="+g.Key+"="+g.Value)
	}
	for _, u := range ws.UseDirs {
		argv = append(argv, "-use="+u.Abs)
	}
	for _, r := range ws.LocalReplaces {
		argv = append(argv, "-replace="+r.OldSpec+"="+r.Abs)
	}
	for _, r := range ws.VersionReplaces {
		argv = append(argv, "-replace="+r.OldSpec+"="+r.NewSpec)
	}
	argv = append(argv, scratchWork)

	proc, err := process.Run(ctx, process.Request{
		Argv:            argv,
		Dir:             scratchDir,
		Env:             goWorkOfflineEnv(),
		Timeout:         impactProbeTimeout,
		MaxCaptureBytes: impactProbeLimit,
	})
	if err != nil {
		return "", "cannot prepare scratch go.work", ctx.Err() != nil
	}
	if proc.Outcome == process.OutcomeCanceled {
		return "", "scratch go.work preparation canceled", true
	}
	if proc.Outcome != process.OutcomeCompleted || proc.CleanupError != nil || proc.ExitCode != 0 {
		return "", "cannot prepare scratch go.work", false
	}

	sumSrc := filepath.Join(ws.ResolvedRoot, "go.work.sum")
	if body, exists, ok := readBoundedFileNoSymlink(sumSrc); !ok {
		return "", "go.work.sum is not a bounded regular file", false
	} else if exists {
		if err := os.WriteFile(filepath.Join(scratchDir, "go.work.sum"), body, 0o600); err != nil {
			return "", "cannot copy go.work.sum to scratch workspace", false
		}
	}
	return scratchWork, "", false
}

func probeImpactPackagesForGoWorkCtx(ctx context.Context, root string, moduleLabels []string, pattern string) ([]testplan.GoImpactPackage, string, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil, "canceled before Go list probe", true
	}
	if strings.TrimSpace(pattern) == "" {
		pattern = "./..."
	}
	if len(moduleLabels) == 0 {
		moduleLabels = []string{""}
	}
	ws, reason, canceled := validateGoWorkForModulesCtx(ctx, root, impactProbeTimeout, moduleDirsFromLabels(root, moduleLabels))
	if canceled || reason != "" {
		return nil, reason, canceled
	}
	tmp, err := os.MkdirTemp("", "dfs-gowork-impact-")
	if err != nil {
		return nil, "cannot create scratch workspace", false
	}
	defer os.RemoveAll(tmp)
	scratchWork, reason, canceled := prepareScratchGoWork(ctx, ws, tmp)
	if canceled || reason != "" {
		return nil, reason, canceled
	}
	env := overrideEnv(goWorkOfflineEnv(), map[string]string{"GOWORK": scratchWork})

	packages := []testplan.GoImpactPackage{}
	for _, label := range moduleLabels {
		modDir := ws.ResolvedRoot
		if label != "" {
			modDir = filepath.Join(ws.ResolvedRoot, filepath.FromSlash(label))
		}
		proc, err := process.Run(ctx, process.Request{
			Argv:            []string{"go", "list", "-deps", "-test", "-json=" + goImpactListFields, "-mod=readonly", pattern},
			Dir:             modDir,
			Env:             env,
			Timeout:         impactProbeTimeout,
			MaxCaptureBytes: impactProbeLimit,
		})
		if err != nil {
			return nil, "Go tool unavailable or could not start", ctx.Err() != nil
		}
		if proc.Outcome == process.OutcomeCanceled {
			return nil, "Go list canceled", true
		}
		if proc.CaptureTruncated {
			return nil, "Go list exceeded bounded output", false
		}
		if proc.Outcome != process.OutcomeCompleted || proc.CleanupError != nil {
			return nil, "Go list timed out or did not cleanly stop", false
		}
		if proc.ExitCode != 0 {
			return nil, "offline Go list failed (dependency/toolchain unavailable or invalid project)", false
		}
		decoder := json.NewDecoder(strings.NewReader(proc.Stdout))
		for {
			var pkg testplan.GoImpactPackage
			decErr := decoder.Decode(&pkg)
			if decErr == io.EOF {
				break
			}
			if decErr != nil || pkg.ImportPath == "" || len(packages) >= maxImpactProbePackages {
				return nil, "Go list graph incomplete or exceeds package limit", false
			}
			pkg.ModuleDir = label
			packages = append(packages, pkg)
		}
	}
	return packages, "", false
}

func readBoundedFileNoSymlink(path string) (body []byte, exists, ok bool) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, true
	}
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() > config.MaxGoModScanBytes {
		return nil, true, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, true, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, config.MaxGoModScanBytes+1))
	if err != nil || len(data) > config.MaxGoModScanBytes {
		return nil, true, false
	}
	return data, true, true
}

func sha256BoundedFile(path string) (digest string, exists, ok bool) {
	body, exists, ok := readBoundedFileNoSymlink(path)
	if !ok || !exists {
		return "", exists, ok
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), true, true
}

func goWorkFingerprintData(ws *validatedGoWork, goWorkMode config.GoWorkMode) (any, []string, bool) {
	workHash, workExists, ok := sha256BoundedFile(ws.GoWorkPath)
	if !ok || !workExists {
		return nil, nil, false
	}
	workSumHash, workSumExists, ok := sha256BoundedFile(filepath.Join(ws.ResolvedRoot, "go.work.sum"))
	if !ok {
		return nil, nil, false
	}
	visible := []string{"go.work"}
	if workSumExists {
		visible = append(visible, "go.work.sum")
	}

	dirMap := make(map[string]goWorkDirEntry, len(ws.UseDirs)+len(ws.LocalReplaces))
	for _, u := range ws.UseDirs {
		dirMap[canonicalRelKey(u.Rel)] = u
	}
	for _, r := range ws.LocalReplaces {
		key := canonicalRelKey(r.Rel)
		if _, exists := dirMap[key]; !exists {
			dirMap[key] = goWorkDirEntry{Rel: r.Rel, Abs: r.Abs}
		}
	}
	entries := make([]goWorkDirEntry, 0, len(dirMap))
	for _, entry := range dirMap {
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Rel < entries[j].Rel })

	modHashes := make([]map[string]string, 0, len(entries))
	for _, entry := range entries {
		modHash, modExists, modOK := sha256BoundedFile(filepath.Join(entry.Abs, "go.mod"))
		if !modOK || !modExists {
			return nil, nil, false
		}
		sumHash, sumExists, sumOK := sha256BoundedFile(filepath.Join(entry.Abs, "go.sum"))
		if !sumOK {
			return nil, nil, false
		}
		modRel := "go.mod"
		sumRel := "go.sum"
		if entry.Rel != "" {
			modRel = entry.Rel + "/go.mod"
			sumRel = entry.Rel + "/go.sum"
		}
		visible = append(visible, modRel)
		if sumExists {
			visible = append(visible, sumRel)
		}
		modHashes = append(modHashes, map[string]string{
			"dir":    entry.Rel,
			"go_mod": modHash,
			"go_sum": sumHash,
		})
	}
	data := map[string]any{
		"gowork_mode":        int(goWorkMode),
		"go":                 ws.Go,
		"toolchain":          ws.Toolchain,
		"go_work_sha256":     workHash,
		"go_work_sum_sha256": workSumHash,
		"modules":            modHashes,
	}
	return data, visible, true
}

func impactFingerprintWithGoWork(root string, cfg config.Config, invocations []invocation, deadline time.Time, session *git.WorktreeSnapshotSession, ws *validatedGoWork) (string, reuse.FingerprintParts, bool) {
	candidates := make([]reuse.Candidate, 0, len(invocations))
	for _, inv := range invocations {
		candidates = append(candidates, reuse.Candidate{Argv: inv.Argv, Label: inv.Label})
	}
	probeEnd := time.Now().Add(3 * time.Second)
	if !deadline.IsZero() && deadline.Before(probeEnd) {
		probeEnd = deadline
	}
	tools, ok := probeGoInputsWithSessionAndWork(root, invocations, probeEnd, session, ws)
	if !ok {
		return "", reuse.FingerprintParts{}, false
	}
	fp, parts := reuse.GoFingerprintWithOptions(candidates, tools, os.Environ(), envPolicyOptions(cfg))
	return fp, parts, fp != ""
}
