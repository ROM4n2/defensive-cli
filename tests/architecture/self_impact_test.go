package architecture

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

// nativeCLIImpactGraph captures the same native Go package/test graph used by
// impact selection, including the CLI's actual production dependency closure.
func nativeCLIImpactGraph(t *testing.T, root, module string) (testplan.GoGraphSnapshot, []string) {
	t.Helper()
	fields := "Dir,ImportPath,Name,ForTest,Module,Imports,TestImports,XTestImports,Deps,GoFiles,CgoFiles,TestGoFiles,XTestGoFiles,EmbedFiles,TestEmbedFiles,XTestEmbedFiles,IgnoredGoFiles,InvalidGoFiles,Error,DepsErrors"
	cmd := exec.Command("go", "list", "-deps", "-test", "-json="+fields, "./...")
	cmd.Dir = root
	cmd.Env = setGoEnv(os.Environ(), map[string]string{"GOOS": runtime.GOOS, "GOARCH": "amd64", "CGO_ENABLED": "0"})
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list failed: %v: %s", err, stderr.String())
	}

	var packages []testplan.GoImpactPackage
	decoder := json.NewDecoder(bytes.NewReader(out))
	for {
		var pkg testplan.GoImpactPackage
		err := decoder.Decode(&pkg)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		packages = append(packages, pkg)
	}

	cli := module + "/cmd/dfs-cli"
	deps := map[string]bool{cli: true}
	for _, pkg := range packages {
		if pkg.ImportPath == cli && pkg.ForTest == "" {
			for _, dep := range pkg.Deps {
				if strings.HasPrefix(dep, module+"/") {
					deps[dep] = true
				}
			}
			break
		}
	}
	if len(deps) <= 1 {
		t.Fatal("no native in-repository CLI dependencies found")
	}

	var paths []string
	for _, pkg := range packages {
		if !deps[pkg.ImportPath] || pkg.ForTest != "" || pkg.Module == nil || !pkg.Module.Main {
			continue
		}
		for _, files := range [][]string{pkg.GoFiles, pkg.CgoFiles, pkg.EmbedFiles} {
			for _, file := range files {
				rel, err := filepath.Rel(root, filepath.Join(pkg.Dir, file))
				if err != nil {
					t.Fatal(err)
				}
				paths = append(paths, filepath.ToSlash(rel))
			}
		}
	}
	if len(paths) == 0 {
		t.Fatal("no CLI production input files found")
	}
	snapshot, reason, ok := testplan.BuildGoGraphSnapshot(root, packages)
	if !ok {
		t.Fatalf("cannot construct native impact graph: %s", reason)
	}
	t.Logf("native CLI production closure: %d packages, %d files", len(deps), len(paths))
	return snapshot, paths
}

func TestSelfImpactCoversCLIBinaryE2E(t *testing.T) {
	root := moduleRoot(t)
	module, err := readModule(root)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Impact.Enabled {
		t.Fatal("repository impact selection is disabled; review this test when changing policy")
	}
	snapshot, inputs := nativeCLIImpactGraph(t, root, module)
	e2e := module + "/tests/e2e"
	if node, ok := snapshot.Nodes[e2e]; !ok || !node.HasTests {
		t.Fatal("CLI E2E test package missing from native graph")
	}
	impactInput := testplan.GoImpactInput{
		ChangeOK: true, OldGraph: &snapshot, NewGraph: &snapshot,
		SharedPaths: cfg.Scopes.SharedPaths,
		AlwaysRun:   cfg.Impact.AlwaysRun,
		// Inspect explicit trigger coverage even if the actual ratio would
		// conservatively choose a full suite (which also covers E2E).
		MaxAffectedRatio: 1,
	}
	for _, trigger := range cfg.Impact.Triggers {
		if trigger.Name == "e2e-cli" && trigger.Cacheable {
			t.Fatal("CLI E2E trigger must not enable unit caching")
		}
		impactInput.Triggers = append(impactInput.Triggers, testplan.ImpactTriggerRule{
			Name: trigger.Name, Paths: trigger.Paths, Packages: trigger.Packages,
			All: trigger.All, Cacheable: trigger.Cacheable,
		})
	}
	scopes := selfScopeInput(t)
	for _, path := range inputs {
		t.Run(path, func(t *testing.T) {
			// Static scopes run before impact selection. A production input
			// must never enter a narrower scope and bypass the E2E trigger.
			if d := selfScopeDecision(scopes, path); d.Active || !d.Fallback {
				t.Fatalf("CLI binary input bypasses impact selection via scopes: %+v", d)
			}
			impactInput.Changes = []testplan.TreeChange{{Status: "M", Path: path}}
			decision := testplan.SelectGoImpact(impactInput)
			if decision.Fallback {
				t.Fatalf("could not exercise dependency trigger for %q: %s", path, decision.FallbackReason)
			}
			for _, unit := range decision.Units {
				if unit.ID == e2e {
					if unit.Cacheable || !strings.Contains(unit.Reason, "trigger:e2e-cli") {
						t.Fatalf("CLI E2E must execute via explicit noncacheable trigger: %+v", unit)
					}
					return
				}
			}
			t.Fatalf("CLI binary input is missing its E2E trigger: %q", path)
		})
	}
}
