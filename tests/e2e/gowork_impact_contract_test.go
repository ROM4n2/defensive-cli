package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func goWorkHermeticEnv(extra map[string]string) []cliOption {
	env := map[string]string{
		"GOENV":             "off",
		"GOFLAGS":           "",
		"GOPROXY":           "off",
		"GOTOOLCHAIN":       "local",
		"GIT_CONFIG_GLOBAL": sharedGitConfig,
	}
	for k, v := range extra {
		env[k] = v
	}
	unset := append(unsetCIEnv(), "GOWORK")
	return []cliOption{withEnv(env), withUnset(unset...), withTimeout(180 * time.Second)}
}

func seedRootlessGoWorkE2E(t *testing.T, repo string) {
	t.Helper()
	initRepo(t, repo)
	files := map[string]string{
		"go.work":                  "go 1.24\n\nuse (\n\t./modA\n\t./modB\n\t./modC\n)\n",
		"modA/go.mod":              "module example.com/modA\n\ngo 1.24\n",
		"modA/lib/lib.go":          "package lib\nfunc Val() int { return 1 }\n",
		"modA/lib/lib_test.go":     "package lib\nimport \"testing\"\nfunc TestVal(t *testing.T) { if Val() != 1 { t.Fatal() } }\n",
		"modA/util/util.go":        "package util\nfunc U() int { return 1 }\n",
		"modA/util/util_test.go":   "package util\nimport \"testing\"\nfunc TestU(t *testing.T) { if U() != 1 { t.Fatal() } }\n",
		"modB/go.mod":              "module example.com/modB\n\ngo 1.24\n",
		"modB/svc/svc.go":          "package svc\nimport \"example.com/modA/lib\"\nfunc Double() int { return lib.Val() * 2 }\n",
		"modB/svc/svc_test.go":     "package svc\nimport \"testing\"\nfunc TestDouble(t *testing.T) { if Double() != 2 { t.Fatal() } }\n",
		"modB/extra/extra.go":      "package extra\nfunc E() int { return 1 }\n",
		"modB/extra/extra_test.go": "package extra\nimport \"testing\"\nfunc TestE(t *testing.T) { if E() != 1 { t.Fatal() } }\n",
		"modC/go.mod":              "module example.com/modC\n\ngo 1.24\n",
		"modC/c.go":                "package modc\nfunc C() int { return 1 }\n",
		"modC/c_test.go":           "package modc\nimport \"testing\"\nfunc TestC(t *testing.T) { if C() != 1 { t.Fatal() } }\n",
	}
	for rel, body := range files {
		writeFile(t, filepath.Join(repo, filepath.FromSlash(rel)), body)
	}
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "seed rootless go.work repo")
}

func TestGoWorkImpactSelectionAndStopReceipt(t *testing.T) {
	e2eParallel(t)
	opts := goWorkHermeticEnv(nil)
	repo := filepath.Join(t.TempDir(), "ws-rootless")
	seedRootlessGoWorkE2E(t, repo)

	// 1. Bare run establishes baseline on rootless go.work (zero config).
	runCLI(t, repo, 0, []string{"run"}, opts...)
	runCLI(t, repo, 0, []string{"check", "--mode", "stop"}, opts...)

	// 2. Edit modA/lib -> selects BOTH modA/lib & modB/svc (2/5 <= 0.6) and signs Stop receipt.
	writeFile(t, filepath.Join(repo, "modA/lib/lib.go"), "package lib\n// change lib\nfunc Val() int { return 1 }\n")
	insp := runCLI(t, repo, 0, []string{"inspect", "--impact", "--json"}, opts...)
	var payload struct {
		Adapter       string   `json:"adapter"`
		Decision      string   `json:"decision"`
		Modules       []string `json:"modules"`
		TotalTestable int      `json:"total_testable"`
		SelectedCount int      `json:"selected_count"`
		Units         []struct {
			ID        string `json:"id"`
			ModuleDir string `json:"module_dir"`
		} `json:"units"`
	}
	if err := json.Unmarshal([]byte(insp.Stdout), &payload); err != nil {
		t.Fatalf("invalid inspect JSON: %v\n%s", err, insp.Stdout)
	}
	if payload.Adapter != "go" || payload.Decision != "impact" || payload.SelectedCount != 2 || payload.TotalTestable != 5 {
		t.Fatalf("unexpected inspect payload after modA edit: %+v", payload)
	}
	gotUnits := map[string]string{}
	for _, u := range payload.Units {
		gotUnits[u.ID] = u.ModuleDir
	}
	if gotUnits["example.com/modA/lib"] != "modA" || gotUnits["example.com/modB/svc"] != "modB" {
		t.Fatalf("unexpected unit ownership: %+v", gotUnits)
	}

	resA := runCLI(t, repo, 0, []string{"run"}, opts...)
	requireContains(t, resA.Stdout, "impact:2/5", "modA edit selects modA+modB")
	runCLI(t, repo, 0, []string{"check", "--mode", "stop"}, opts...)

	// 3. Revert modA/lib, edit modB/svc -> selects ONLY modB/svc (1/5).
	runGit(t, repo, "checkout", "--", "modA/lib/lib.go")
	writeFile(t, filepath.Join(repo, "modB/svc/svc.go"), "package svc\nimport \"example.com/modA/lib\"\n// change svc\nfunc Double() int { return lib.Val() * 2 }\n")
	resB := runCLI(t, repo, 0, []string{"run"}, opts...)
	requireContains(t, resB.Stdout, "impact:1/5", "modB edit selects only modB")
	runCLI(t, repo, 0, []string{"check", "--mode", "stop"}, opts...)

	// 4. Edit go.work -> falls back to full suite.
	workPath := filepath.Join(repo, "go.work")
	origWork := string(readFile(t, workPath))
	writeFile(t, workPath, origWork+"\n// workspace changed\n")
	resWork := runCLI(t, repo, 0, []string{"run"}, opts...)
	if strings.Contains(resWork.Stdout, "impact:") {
		t.Fatalf("expected full fallback after go.work edit, got:\n%s", resWork.Stdout)
	}
	requireContains(t, resWork.Stdout, "verified", "full fallback verified")
}

func TestGoWorkWithRootModuleAndNestedModule(t *testing.T) {
	e2eParallel(t)
	opts := goWorkHermeticEnv(nil)
	repo := initRepo(t, filepath.Join(t.TempDir(), "ws-rooted"))
	files := map[string]string{
		"go.work":            "go 1.24\n\nuse (\n\t.\n\t./nested\n)\n",
		"go.mod":             "module example.com/root\n\ngo 1.24\n",
		"root.go":            "package root\nfunc R() int { return 1 }\n",
		"root_test.go":       "package root\nimport \"testing\"\nfunc TestR(t *testing.T) { if R() != 1 { t.Fatal() } }\n",
		"extra/e.go":         "package extra\nfunc E() int { return 1 }\n",
		"extra/e_test.go":    "package extra\nimport \"testing\"\nfunc TestE(t *testing.T) { if E() != 1 { t.Fatal() } }\n",
		"nested/go.mod":      "module example.com/nested\n\ngo 1.24\n",
		"nested/n.go":        "package nested\nimport \"example.com/root\"\nfunc N() int { return root.R() + 1 }\n",
		"nested/n_test.go":   "package nested\nimport \"testing\"\nfunc TestN(t *testing.T) { if N() != 2 { t.Fatal() } }\n",
		"nested/u/u.go":      "package u\nfunc U() int { return 1 }\n",
		"nested/u/u_test.go": "package u\nimport \"testing\"\nfunc TestU(t *testing.T) { if U() != 1 { t.Fatal() } }\n",
	}
	for rel, body := range files {
		writeFile(t, filepath.Join(repo, filepath.FromSlash(rel)), body)
	}
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "seed rooted go.work repo")

	runCLI(t, repo, 0, []string{"run"}, opts...)
	writeFile(t, filepath.Join(repo, "root.go"), "package root\n// change root\nfunc R() int { return 1 }\n")
	res := runCLI(t, repo, 0, []string{"run"}, opts...)
	requireContains(t, res.Stdout, "impact:2/4", "root change propagates to nested module")
	runCLI(t, repo, 0, []string{"check", "--mode", "stop"}, opts...)
}

func TestGoWorkFailClosedFallbacks(t *testing.T) {
	e2eParallel(t)
	// 1. External use.
	t.Run("external-use", func(t *testing.T) {
		ext := t.TempDir()
		writeFile(t, filepath.Join(ext, "go.mod"), "module example.com/ext\n\ngo 1.24\n")
		writeFile(t, filepath.Join(ext, "ext.go"), "package ext\nfunc X() int { return 1 }\n")
		repo := filepath.Join(t.TempDir(), "ws-ext-use")
		seedRootlessGoWorkE2E(t, repo)
		relExt, err := filepath.Rel(repo, ext)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(repo, "go.work"), "go 1.24\nuse (\n\t./modA\n\t./modB\n\t./modC\n\t"+filepath.ToSlash(relExt)+"\n)\n")
		runGit(t, repo, "add", "-A")
		runGit(t, repo, "commit", "-qm", "add external use")
		res := runCLI(t, repo, 0, []string{"run"}, goWorkHermeticEnv(nil)...)
		requireContains(t, res.Stdout, "outside repository root", "external use notice")
	})

	// 2. External local replace.
	t.Run("external-replace", func(t *testing.T) {
		ext := t.TempDir()
		writeFile(t, filepath.Join(ext, "go.mod"), "module example.com/extrep\n\ngo 1.24\n")
		repo := filepath.Join(t.TempDir(), "ws-ext-rep")
		seedRootlessGoWorkE2E(t, repo)
		relExt, err := filepath.Rel(repo, ext)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(repo, "go.work"), "go 1.24\nuse (\n\t./modA\n\t./modB\n\t./modC\n)\nreplace example.com/extrep => "+filepath.ToSlash(relExt)+"\n")
		runGit(t, repo, "add", "-A")
		runGit(t, repo, "commit", "-qm", "add external replace")
		res := runCLI(t, repo, 0, []string{"run"}, goWorkHermeticEnv(nil)...)
		requireContains(t, res.Stdout, "external local replace outside repository", "external replace notice")
	})

	// 3. Omitted nested go.mod: fails closed to full suite including modD
	// (which Go refuses to test under a workspace that omits it).
	t.Run("omitted-module", func(t *testing.T) {
		repo := filepath.Join(t.TempDir(), "ws-omitted")
		seedRootlessGoWorkE2E(t, repo)
		writeFile(t, filepath.Join(repo, "modD/go.mod"), "module example.com/modD\n\ngo 1.24\n")
		writeFile(t, filepath.Join(repo, "modD/d.go"), "package modd\n")
		writeFile(t, filepath.Join(repo, "modD/d_test.go"), "package modd\nimport \"testing\"\nfunc TestD(t *testing.T) {}\n")
		res := runCLI(t, repo, 1, []string{"run"}, goWorkHermeticEnv(nil)...)
		requireContains(t, res.Stdout, "does not list all repository Go modules", "omitted module notice")
		requireContains(t, res.Stderr, "modD", "omitted module reported in block")
		runCLI(t, repo, 1, []string{"check", "--mode", "stop"}, goWorkHermeticEnv(nil)...)
	})

	// 4. Custom GOWORK env pointing to another workspace file.
	t.Run("custom-gowork-env", func(t *testing.T) {
		repo := filepath.Join(t.TempDir(), "ws-custom-env")
		seedRootlessGoWorkE2E(t, repo)
		otherWork := filepath.Join(t.TempDir(), "go.work")
		writeFile(t, otherWork, "go 1.24\nuse (\n\t"+filepath.Join(repo, "modA")+"\n\t"+filepath.Join(repo, "modB")+"\n\t"+filepath.Join(repo, "modC")+"\n)\n")
		res := runCLI(t, repo, 0, []string{"run"}, goWorkHermeticEnv(map[string]string{"GOWORK": otherWork})...)
		requireContains(t, res.Stdout, "custom GOWORK env requires full suite", "custom GOWORK notice")
	})
}

func TestGoWorkInspectZeroMutationAndTargetedProofReuse(t *testing.T) {
	e2eParallel(t)
	opts := goWorkHermeticEnv(nil)
	repo := filepath.Join(t.TempDir(), "ws-proof")
	seedRootlessGoWorkE2E(t, repo)

	runCLI(t, repo, 0, []string{"run"}, opts...)

	// Edit modB/svc only.
	writeFile(t, filepath.Join(repo, "modB/svc/svc.go"), "package svc\nimport \"example.com/modA/lib\"\n// proof edit\nfunc Double() int { return lib.Val() * 2 }\n")

	// Verify inspect --impact --json does not mutate go.work / go.mod files.
	manifestPaths := []string{
		filepath.Join(repo, "go.work"),
		filepath.Join(repo, "modA/go.mod"),
		filepath.Join(repo, "modB/go.mod"),
		filepath.Join(repo, "modC/go.mod"),
	}
	before := make(map[string]string, len(manifestPaths))
	beforeTime := make(map[string]time.Time, len(manifestPaths))
	for _, p := range manifestPaths {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		before[p] = string(readFile(t, p))
		beforeTime[p] = info.ModTime()
	}
	insp := runCLI(t, repo, 0, []string{"inspect", "--impact", "--json"}, opts...)
	requireContains(t, insp.Stdout, `"decision": "impact"`, "inspect reports impact")
	for _, p := range manifestPaths {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if string(readFile(t, p)) != before[p] || !info.ModTime().Equal(beforeTime[p]) {
			t.Fatalf("inspect mutated %s", p)
		}
	}

	// Targeted run writes reusable UnitProof for modB packages.
	tRes := runCLI(t, repo, 0, []string{"run", "./modB/..."}, opts...)
	requireContains(t, tRes.Stdout, "(proof saved: 2 unit", "targeted modB proof saved")

	// Subsequent bare run reuses the saved proof for modB/svc.
	bRes := runCLI(t, repo, 0, []string{"run"}, opts...)
	requireContains(t, bRes.Stdout, "reused", "bare run reuses targeted modB proof")
	requireContains(t, bRes.Stdout, "impact:1/5", "bare run scope is impact:1/5")
}
