package run

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/process"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

const (
	goWorkOutsideReason        = "go.work uses module outside repository root"
	goWorkExternalReplaceError = "go.work external local replace outside repository requires full suite"
	goWorkMissingModuleReason  = "go.work does not list all repository Go modules"
	goImpactListFields         = "Dir,ImportPath,Name,ForTest,Module,Imports,TestImports,XTestImports,Deps,GoFiles,CgoFiles,TestGoFiles,XTestGoFiles,EmbedFiles,TestEmbedFiles,XTestEmbedFiles,IgnoredGoFiles,InvalidGoFiles,Error,DepsErrors"
)

type goWorkGodebugJSON struct {
	Key   string `json:"Key"`
	Value string `json:"Value"`
}

type goWorkUseJSON struct {
	DiskPath   string `json:"DiskPath"`
	ModulePath string `json:"ModulePath"`
}

type goWorkModRefJSON struct {
	Path    string `json:"Path"`
	Version string `json:"Version"`
}

type goWorkReplaceJSON struct {
	Old goWorkModRefJSON `json:"Old"`
	New goWorkModRefJSON `json:"New"`
}

type goWorkJSON struct {
	Go        string              `json:"Go"`
	Toolchain string              `json:"Toolchain"`
	Godebug   []goWorkGodebugJSON `json:"Godebug"`
	Use       []goWorkUseJSON     `json:"Use"`
	Replace   []goWorkReplaceJSON `json:"Replace"`
}

type goWorkDirEntry struct {
	Rel string
	Abs string
}

type goWorkReplaceEntry struct {
	OldSpec string
	Rel     string
	Abs     string
}

type goWorkVersionReplaceEntry struct {
	OldSpec string
	NewSpec string
}

type validatedGoWork struct {
	ResolvedRoot    string
	GoWorkPath      string
	Go              string
	Toolchain       string
	Godebug         []goWorkGodebugJSON
	UseDirs         []goWorkDirEntry
	LocalReplaces   []goWorkReplaceEntry
	VersionReplaces []goWorkVersionReplaceEntry
}

func hasGoProjectRoot(root string) bool {
	return config.HasGoProjectRoot(root)
}

func canonicalRelKey(rel string) string {
	norm := filepath.ToSlash(filepath.Clean(rel))
	if norm == "." {
		norm = ""
	}
	if runtime.GOOS == "windows" {
		return strings.ToLower(norm)
	}
	return norm
}

func resolveCleanAbs(path string) (string, bool) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", false
	}
	abs, err := filepath.Abs(resolved)
	if err != nil {
		return "", false
	}
	return filepath.Clean(abs), true
}

func isRelInsideRoot(resolvedRoot, target string) (string, bool) {
	rel, err := filepath.Rel(resolvedRoot, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	slash := filepath.ToSlash(rel)
	if slash == "." {
		return "", true
	}
	return slash, true
}

func goWorkOfflineEnv() []string {
	overrides := map[string]string{
		"GOTOOLCHAIN": "local",
		"GOPROXY":     "off",
		"GOSUMDB":     "off",
		"GOVCS":       "*:off",
		"GONOPROXY":   "none",
		"GOENV":       "off",
		"GOWORK":      "off",
		"GOFLAGS":     "",
	}
	if cgo := strings.TrimSpace(os.Getenv("CGO_ENABLED")); cgo != "" {
		overrides["CGO_ENABLED"] = cgo
	}
	return overrideEnv(os.Environ(), overrides)
}

func validateGoWorkManifest(resolvedRoot, candidate string) (rel, resolvedDir string, ok bool) {
	info, err := os.Lstat(candidate)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", "", false
	}
	manifest := filepath.Join(candidate, "go.mod")
	mInfo, err := os.Lstat(manifest)
	if err != nil || mInfo.Mode()&os.ModeSymlink != 0 || !mInfo.Mode().IsRegular() || mInfo.Size() > config.MaxGoModScanBytes {
		return "", "", false
	}
	resolvedDir, ok = resolveCleanAbs(candidate)
	if !ok {
		return "", "", false
	}
	rel, inside := isRelInsideRoot(resolvedRoot, resolvedDir)
	if !inside {
		return "", "", false
	}
	resolvedManifest, ok := resolveCleanAbs(manifest)
	if !ok {
		return "", "", false
	}
	if _, mInside := isRelInsideRoot(resolvedRoot, resolvedManifest); !mInside {
		return "", "", false
	}
	if !config.SameResolvedPath(resolvedManifest, filepath.Join(resolvedDir, "go.mod")) {
		return "", "", false
	}
	return rel, resolvedDir, true
}

func validateGoWorkCtx(ctx context.Context, root string, timeout time.Duration) (*validatedGoWork, string, bool) {
	return validateGoWorkForModulesCtx(ctx, root, timeout, nil)
}

func validateGoWorkForModulesCtx(ctx context.Context, root string, timeout time.Duration, requiredModules []string) (*validatedGoWork, string, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil, "canceled before go.work probe", true
	}
	if timeout <= 0 {
		return nil, "go.work probe timed out", false
	}
	resolvedRoot, ok := resolveCleanAbs(root)
	if !ok {
		return nil, "cannot resolve repository root for go.work", false
	}
	goWorkPath := filepath.Join(resolvedRoot, "go.work")
	wInfo, err := os.Lstat(goWorkPath)
	if err != nil || wInfo.Mode()&os.ModeSymlink != 0 || !wInfo.Mode().IsRegular() || wInfo.Size() > config.MaxGoModScanBytes {
		return nil, "go.work is not a bounded regular file", false
	}
	sumPath := filepath.Join(resolvedRoot, "go.work.sum")
	if sInfo, err := os.Lstat(sumPath); err == nil {
		if sInfo.Mode()&os.ModeSymlink != 0 || !sInfo.Mode().IsRegular() || sInfo.Size() > config.MaxGoModScanBytes {
			return nil, "go.work.sum is not a bounded regular file", false
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, "cannot inspect go.work.sum", false
	}

	proc, err := process.Run(ctx, process.Request{
		Argv:            []string{"go", "work", "edit", "-json", goWorkPath},
		Dir:             resolvedRoot,
		Env:             goWorkOfflineEnv(),
		Timeout:         timeout,
		MaxCaptureBytes: impactProbeLimit,
	})
	if err != nil {
		return nil, "cannot inspect go.work", ctx.Err() != nil
	}
	if proc.Outcome == process.OutcomeCanceled {
		return nil, "go.work inspection canceled", true
	}
	if proc.CaptureTruncated || proc.Outcome != process.OutcomeCompleted || proc.CleanupError != nil || proc.ExitCode != 0 {
		return nil, "cannot inspect go.work", false
	}
	var parsed goWorkJSON
	if err := json.Unmarshal([]byte(proc.Stdout), &parsed); err != nil {
		return nil, "malformed go.work JSON metadata", false
	}
	if len(parsed.Use) == 0 {
		return nil, "go.work has no use directives", false
	}

	useSet := make(map[string]bool, len(parsed.Use))
	useDirs := make([]goWorkDirEntry, 0, len(parsed.Use))
	for _, u := range parsed.Use {
		disk := strings.TrimSpace(u.DiskPath)
		if disk == "" {
			return nil, goWorkOutsideReason, false
		}
		candidate := disk
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(resolvedRoot, filepath.FromSlash(disk))
		}
		rel, resolvedDir, valid := validateGoWorkManifest(resolvedRoot, candidate)
		if !valid {
			return nil, goWorkOutsideReason, false
		}
		key := canonicalRelKey(rel)
		if useSet[key] {
			continue
		}
		useSet[key] = true
		useDirs = append(useDirs, goWorkDirEntry{Rel: rel, Abs: resolvedDir})
	}
	sort.Slice(useDirs, func(i, j int) bool { return useDirs[i].Rel < useDirs[j].Rel })

	localReplaces := make([]goWorkReplaceEntry, 0)
	versionReplaces := make([]goWorkVersionReplaceEntry, 0)
	for _, r := range parsed.Replace {
		oldPath := strings.TrimSpace(r.Old.Path)
		newPath := strings.TrimSpace(r.New.Path)
		if oldPath == "" || newPath == "" {
			return nil, "malformed go.work replace entry", false
		}
		oldSpec := oldPath
		if r.Old.Version != "" {
			oldSpec = oldPath + "@" + r.Old.Version
		}
		if r.New.Version != "" {
			versionReplaces = append(versionReplaces, goWorkVersionReplaceEntry{
				OldSpec: oldSpec,
				NewSpec: newPath + "@" + r.New.Version,
			})
			continue
		}
		candidate := newPath
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(resolvedRoot, filepath.FromSlash(newPath))
		}
		rel, resolvedTarget, valid := validateGoWorkManifest(resolvedRoot, candidate)
		if !valid {
			return nil, goWorkExternalReplaceError, false
		}
		localReplaces = append(localReplaces, goWorkReplaceEntry{
			OldSpec: oldSpec,
			Rel:     rel,
			Abs:     resolvedTarget,
		})
	}

	checkModules := requiredModules
	if len(checkModules) == 0 {
		checkModules = testplan.GoModuleDirs(resolvedRoot)
	}
	for _, modDir := range checkModules {
		resolvedMod, modOK := resolveCleanAbs(modDir)
		if !modOK {
			return nil, goWorkMissingModuleReason, false
		}
		rel, inside := isRelInsideRoot(resolvedRoot, resolvedMod)
		if !inside || !useSet[canonicalRelKey(rel)] {
			return nil, goWorkMissingModuleReason, false
		}
	}

	return &validatedGoWork{
		ResolvedRoot:    resolvedRoot,
		GoWorkPath:      goWorkPath,
		Go:              parsed.Go,
		Toolchain:       parsed.Toolchain,
		Godebug:         parsed.Godebug,
		UseDirs:         useDirs,
		LocalReplaces:   localReplaces,
		VersionReplaces: versionReplaces,
	}, "", false
}
