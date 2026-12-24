package run

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/internal/config"
	"github.com/ROM4n2/defensive-cli/internal/git"
	"github.com/ROM4n2/defensive-cli/internal/process"
	"github.com/ROM4n2/defensive-cli/internal/storage"
	"github.com/ROM4n2/defensive-cli/internal/testplan"
)

const impactProbeTimeout = 15 * time.Second
const impactProbeLimit = 8 * 1024 * 1024

// InspectImpact computes current-only candidates. It intentionally cannot
// authorize a reduced run: the verified old graph and runtime identity have
// not been persisted. Runtime file access and cross-process tests remain opaque.
func InspectImpact(options Options) InspectResult {
	result := InspectResult{Lines: []string{"Go impact plan: FULL (advisory only; no tests or receipt)."}, Action: "use the full test entry; candidates are research evidence, not coverage."}
	root := resolveRoot(options.ExplicitCwd)
	if root == "" {
		result.Reason = "inspect requires a Git worktree"
		result.ExitCode = 1
		return result
	}
	dir, ok := git.Dir(root)
	if !ok || !git.IsInsideWorkTree(root) {
		result.Reason = "inspect requires a Git worktree"
		result.ExitCode = 1
		return result
	}
	baseline := storage.Load(storage.StatePath(dir))
	if _, err := time.Parse(time.RFC3339, baseline.VerifiedAt); err != nil || baseline.Target != "all" || baseline.TreeHash == "" || baseline.FailCount != 0 {
		return impactNote(result, "no trusted full receipt tree; graph probe skipped")
	}
	changes, ok := git.ImpactChangedPaths(root, baseline.TreeHash)
	if !ok {
		return impactNote(result, "baseline diff has unknown/add/delete/rename inputs; graph probe skipped")
	}
	if len(changes) == 0 {
		return impactNote(result, "no tracked changes visible from receipt; full remains required")
	}
	for _, path := range changes {
		if !strings.HasSuffix(path, ".go") {
			return impactNote(result, "shared configuration or non-Go resource changed; graph probe skipped")
		}
	}
	if strings.TrimSpace(os.Getenv("GOFLAGS")) != "" {
		return impactNote(result, "custom GOFLAGS requires manual review; graph probe skipped")
	}
	facts, err := config.InspectRoot(root)
	if err != nil || len(facts.Projects) != 1 || facts.Projects[0].Engine != "Go" {
		return impactNote(result, "mixed or unknown project; graph probe skipped")
	}
	nested, nestedErr := testplan.Discover(root)
	if nestedErr != nil || len(nested) != 0 {
		return impactNote(result, "mixed, unknown or nested project; graph probe skipped")
	}
	packages, reason := probeImpactPackages(root)
	if reason != "" {
		return impactNote(result, reason)
	}
	candidates, ok := testplan.GoImpactCandidates(root, packages, changes)
	if !ok {
		return impactNote(result, "unknown file/build variant or incomplete package graph")
	}
	result.Lines = append(result.Lines, fmt.Sprintf("Current reverse-import candidates: %d (from %d changed files).", len(candidates), len(changes)))
	for i, name := range candidates {
		if i == 20 {
			result.Lines = append(result.Lines, fmt.Sprintf("... %d more candidates", len(candidates)-i))
			break
		}
		if len(name) <= 128 {
			result.Lines = append(result.Lines, fmt.Sprintf("  %q", name))
		} else {
			result.Lines = append(result.Lines, "  (long package name omitted)")
		}
	}
	return impactNote(result, "verified previous graph/toolchain identity unavailable; runtime dependencies and cross-process E2E are not represented")
}

func impactNote(result InspectResult, reason string) InspectResult {
	result.Lines = append(result.Lines, "Fallback: "+reason+".")
	return result
}

func probeImpactPackages(root string) ([]testplan.GoImpactPackage, string) {
	packages, reason, _ := probeImpactPackagesCtx(context.Background(), root)
	return packages, reason
}

func probeImpactPackagesCtx(ctx context.Context, root string) ([]testplan.GoImpactPackage, string, bool) {
	if ctx != nil && ctx.Err() != nil {
		return nil, "canceled before Go list probe", true
	}
	tmp, err := os.MkdirTemp("", "dfs-go-impact-")
	if err != nil {
		return nil, "cannot create scratch module", false
	}
	defer os.RemoveAll(tmp)
	if !config.PrepareGoImpactModule(root, tmp) {
		return nil, "unsupported module/configuration; graph probe skipped", false
	}
	fields := "Dir,ImportPath,Name,ForTest,Module,Imports,TestImports,XTestImports,Deps,GoFiles,CgoFiles,TestGoFiles,XTestGoFiles,EmbedFiles,TestEmbedFiles,XTestEmbedFiles,IgnoredGoFiles,InvalidGoFiles,Error,DepsErrors"
	overrides := map[string]string{
		"GOTOOLCHAIN": "local", "GOPROXY": "off", "GOSUMDB": "off", "GOVCS": "*:off", "GONOPROXY": "none",
		"GOENV": "off", "GOWORK": "off", "GOFLAGS": "",
	}
	if cgo := strings.TrimSpace(os.Getenv("CGO_ENABLED")); cgo != "" {
		overrides["CGO_ENABLED"] = cgo
	}
	env := overrideEnv(os.Environ(), overrides)
	if ctx == nil {
		ctx = context.Background()
	}
	proc, err := process.Run(ctx, process.Request{
		Argv: []string{"go", "list", "-deps", "-test", "-json=" + fields, "-mod=readonly", "-modfile=" + filepath.Join(tmp, "go.mod"), "./..."},
		Dir:  root, Env: env, Timeout: impactProbeTimeout, MaxCaptureBytes: impactProbeLimit,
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
	packages := []testplan.GoImpactPackage{}
	for {
		var pkg testplan.GoImpactPackage
		err := decoder.Decode(&pkg)
		if err == io.EOF {
			break
		}
		if err != nil || pkg.ImportPath == "" || len(packages) >= 20000 {
			return nil, "Go list graph incomplete or exceeds package limit", false
		}
		packages = append(packages, pkg)
	}
	return packages, "", false
}
