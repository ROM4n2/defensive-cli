package run

import (
	"errors"
	"path/filepath"
	"runtime"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/git"
	"github.com/ROM4n2/defensive-cli/v5/internal/receipt"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func (o Options) hostPlatform() (string, string) {
	if o.hostOS != "" && o.hostArch != "" {
		return o.hostOS, o.hostArch
	}
	return runtime.GOOS, runtime.GOARCH
}

func goModuleConstraints(rules []config.GoModuleRule) []testplan.GoModuleConstraint {
	if len(rules) == 0 {
		return nil
	}
	out := make([]testplan.GoModuleConstraint, len(rules))
	for i, rule := range rules {
		out[i] = testplan.GoModuleConstraint{
			Path:      rule.Path,
			Platforms: append([]string(nil), rule.Platforms...),
			Reason:    rule.Reason,
		}
	}
	return out
}

func resolveGoModules(root string, cfg config.Config, options Options) ([]string, []receipt.SkippedModule, *Result) {
	discovered := testplan.GoModuleDirs(root)
	if len(cfg.GoModules) == 0 {
		return discovered, nil, nil
	}
	hostOS, hostArch := options.hostPlatform()
	active, skipped, err := testplan.FilterGoModules(root, discovered, goModuleConstraints(cfg.GoModules), hostOS, hostArch)
	if err != nil {
		var filterErr *testplan.GoModuleFilterError
		if errors.As(err, &filterErr) {
			res := blocked("run: "+filterErr.Message, filterErr.Action)
			return nil, nil, &res
		}
		res := blocked("run: "+err.Error(), "fix [[tests.go_modules]] in .dfs.toml.")
		return nil, nil, &res
	}
	var recSkipped []receipt.SkippedModule
	if len(skipped) > 0 {
		recSkipped = make([]receipt.SkippedModule, len(skipped))
		for i, mod := range skipped {
			recSkipped[i] = receipt.SkippedModule{Path: mod.Path, Reason: mod.Reason}
		}
	}
	return active, recSkipped, nil
}

func goModuleInvocationsWithOptions(root string, argv []string, cfg config.Config, options Options) ([]invocation, []receipt.SkippedModule, *Result) {
	modules, skipped, failure := resolveGoModules(root, cfg, options)
	if failure != nil {
		return nil, nil, failure
	}
	resolvedRoot := git.ResolveAbs(root)
	if len(modules) == 0 || (len(modules) == 1 && git.ResolveAbs(modules[0]) == resolvedRoot) {
		return []invocation{{Argv: argv}}, skipped, nil
	}
	invocations := make([]invocation, 0, len(modules))
	for _, module := range modules {
		label := ""
		if rel, relErr := filepath.Rel(resolvedRoot, module); relErr == nil && rel != "." {
			label = filepath.ToSlash(rel)
		}
		invocations = append(invocations, invocation{
			Argv:  testplan.WithGoDir(argv, module, resolvedRoot),
			Label: label,
		})
	}
	return invocations, skipped, nil
}

func moduleDirsFromLabels(root string, labels []string) []string {
	if len(labels) == 0 {
		return nil
	}
	out := make([]string, 0, len(labels))
	for _, label := range labels {
		if label == "" || label == "." {
			out = append(out, root)
		} else {
			out = append(out, filepath.Join(root, filepath.FromSlash(label)))
		}
	}
	return out
}

func activeModuleDirsForGoWork(root string, cfg config.Config, options Options) []string {
	active, _, failure := resolveGoModules(root, cfg, options)
	if failure != nil {
		return nil
	}
	return active
}
