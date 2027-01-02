package run

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/config"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func writeGoWorkFile(t *testing.T, root, rel, body string) string {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return full
}

func seedRootlessGoWorkRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeGoWorkFile(t, root, "go.work", "go 1.24\n\nuse (\n\t./modA\n\t./modB\n)\n")
	writeGoWorkFile(t, root, "modA/go.mod", "module example.com/modA\n\ngo 1.24\n")
	writeGoWorkFile(t, root, "modA/lib/lib.go", "package lib\nfunc Val() int { return 7 }\n")
	writeGoWorkFile(t, root, "modA/lib/lib_test.go", "package lib\nimport \"testing\"\nfunc TestVal(t *testing.T) { if Val() != 7 { t.Fatal() } }\n")
	writeGoWorkFile(t, root, "modB/go.mod", "module example.com/modB\n\ngo 1.24\n")
	writeGoWorkFile(t, root, "modB/svc/svc.go", "package svc\nimport \"example.com/modA/lib\"\nfunc Double() int { return lib.Val() * 2 }\n")
	writeGoWorkFile(t, root, "modB/svc/svc_test.go", "package svc\nimport \"testing\"\nfunc TestDouble(t *testing.T) { if Double() != 14 { t.Fatal() } }\n")
	return root
}

func TestGoModuleInvocationsRootlessSingleNestedModule(t *testing.T) {
	root := t.TempDir()
	writeGoWorkFile(t, root, "go.work", "go 1.24\nuse ./only\n")
	writeGoWorkFile(t, root, "only/go.mod", "module example.com/only\n\ngo 1.24\n")
	invs := goModuleInvocations(root, []string{"go", "test", "./..."})
	if len(invs) != 1 || invs[0].Label != "only" {
		t.Fatalf("invs = %+v, want single label=only", invs)
	}
	wantArgv := []string{"go", "-C", "only", "test", "./..."}
	if !reflect.DeepEqual(invs[0].Argv, wantArgv) {
		t.Fatalf("argv = %v, want %v", invs[0].Argv, wantArgv)
	}
}

func TestGoWorkProbeZeroMutationAndCrossModuleSnapshot(t *testing.T) {
	t.Setenv("GOWORK", "")
	root := seedRootlessGoWorkRepo(t)
	writeGoWorkFile(t, root, "go.work.sum", "")

	tracked := []string{"go.work", "go.work.sum", "modA/go.mod", "modB/go.mod"}
	type fileSnap struct {
		body  string
		mtime time.Time
	}
	before := make(map[string]fileSnap, len(tracked))
	for _, rel := range tracked {
		p := filepath.Join(root, filepath.FromSlash(rel))
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		body, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		before[rel] = fileSnap{body: string(body), mtime: info.ModTime()}
	}

	pkgs, reason, canceled := probeImpactPackagesForModulesCtx(context.Background(), root, []string{"modA", "modB"})
	if canceled || reason != "" {
		t.Fatalf("probe failed: reason=%q canceled=%v", reason, canceled)
	}
	snap, snapReason, ok := testplan.BuildGoGraphSnapshot(root, pkgs)
	if !ok {
		t.Fatalf("BuildGoGraphSnapshot failed: %s", snapReason)
	}
	if snap.Nodes["example.com/modA/lib"].ModuleDir != "modA" {
		t.Fatalf("modA owner = %+v", snap.Nodes["example.com/modA/lib"])
	}
	if snap.Nodes["example.com/modB/svc"].ModuleDir != "modB" {
		t.Fatalf("modB owner = %+v", snap.Nodes["example.com/modB/svc"])
	}

	for _, rel := range tracked {
		p := filepath.Join(root, filepath.FromSlash(rel))
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		body, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if string(body) != before[rel].body || !info.ModTime().Equal(before[rel].mtime) {
			t.Fatalf("repo file %s mutated during probe (mtime %v -> %v)", rel, before[rel].mtime, info.ModTime())
		}
	}
}

func TestGoWorkValidationFailClosedReasons(t *testing.T) {
	t.Setenv("GOWORK", "")
	// External use directory.
	extDir := t.TempDir()
	writeGoWorkFile(t, extDir, "go.mod", "module example.com/ext\n\ngo 1.24\n")
	repoExtUse := seedRootlessGoWorkRepo(t)
	relExt, err := filepath.Rel(repoExtUse, extDir)
	if err != nil {
		t.Fatal(err)
	}
	writeGoWorkFile(t, repoExtUse, "go.work", "go 1.24\nuse (\n\t./modA\n\t./modB\n\t"+filepath.ToSlash(relExt)+"\n)\n")
	if _, reason, _ := validateGoWorkCtx(context.Background(), repoExtUse, impactProbeTimeout); !strings.Contains(reason, goWorkOutsideReason) {
		t.Fatalf("external use reason = %q, want %q", reason, goWorkOutsideReason)
	}

	// External local replace.
	repoExtRep := seedRootlessGoWorkRepo(t)
	writeGoWorkFile(t, repoExtRep, "go.work", "go 1.24\nuse (\n\t./modA\n\t./modB\n)\nreplace example.com/foo => "+filepath.ToSlash(relExt)+"\n")
	if _, reason, _ := validateGoWorkCtx(context.Background(), repoExtRep, impactProbeTimeout); !strings.Contains(reason, goWorkExternalReplaceError) {
		t.Fatalf("external replace reason = %q, want %q", reason, goWorkExternalReplaceError)
	}

	// Omitted nested repo go.mod.
	repoOmitted := seedRootlessGoWorkRepo(t)
	writeGoWorkFile(t, repoOmitted, "modC/go.mod", "module example.com/modC\n\ngo 1.24\n")
	if _, reason, _ := validateGoWorkCtx(context.Background(), repoOmitted, impactProbeTimeout); !strings.Contains(reason, goWorkMissingModuleReason) {
		t.Fatalf("omitted module reason = %q, want %q", reason, goWorkMissingModuleReason)
	}

	// Empty use.
	repoEmpty := seedRootlessGoWorkRepo(t)
	writeGoWorkFile(t, repoEmpty, "go.work", "go 1.24\n")
	if _, reason, _ := validateGoWorkCtx(context.Background(), repoEmpty, impactProbeTimeout); reason == "" {
		t.Fatal("empty go.work use must fail closed")
	}

	// Malformed go.work.
	repoBad := seedRootlessGoWorkRepo(t)
	writeGoWorkFile(t, repoBad, "go.work", "go 1.24\nuse (\n")
	if _, reason, _ := validateGoWorkCtx(context.Background(), repoBad, impactProbeTimeout); reason == "" {
		t.Fatal("malformed go.work must fail closed")
	}
}

func TestGoWorkFingerprintIncludesManifestHashesAndRejectsCustomEnv(t *testing.T) {
	t.Setenv("GOWORK", "")
	root := seedRootlessGoWorkRepo(t)
	runGitInTest(t, root, "init", "-b", "main")
	runGitInTest(t, root, "add", "-A")
	cfg := config.Defaults(root, []string{"go", "test", "./..."})
	invs := uncachedImpactInvocations(goModuleInvocations(root, cfg.TestCommand))

	fp1, _, ok := impactFingerprintWithGoWork(root, cfg, invs, time.Now().Add(10*time.Second), nil, nil)
	if !ok || fp1 == "" {
		t.Fatal("expected valid go.work fingerprint")
	}

	// Editing go.work.sum changes the fingerprint.
	writeGoWorkFile(t, root, "go.work.sum", "example.com/x v0.1.0 h1:abc=\n")
	runGitInTest(t, root, "add", "go.work.sum")
	fp2, _, ok := impactFingerprintWithGoWork(root, cfg, invs, time.Now().Add(10*time.Second), nil, nil)
	if !ok || fp2 == fp1 {
		t.Fatalf("expected fingerprint change on go.work.sum add (ok=%v, fp1=%s, fp2=%s)", ok, fp1, fp2)
	}

	// Editing a workspace member go.mod changes the fingerprint.
	writeGoWorkFile(t, root, "modA/go.mod", "module example.com/modA\n\ngo 1.24\n// touched\n")
	fp3, _, ok := impactFingerprintWithGoWork(root, cfg, invs, time.Now().Add(10*time.Second), nil, nil)
	if !ok || fp3 == fp2 {
		t.Fatalf("expected fingerprint change on modA/go.mod edit (ok=%v, fp2=%s, fp3=%s)", ok, fp2, fp3)
	}

	// Custom GOWORK fails closed.
	other := filepath.Join(t.TempDir(), "other.work")
	writeGoWorkFile(t, filepath.Dir(other), filepath.Base(other), "go 1.24\n")
	t.Setenv("GOWORK", other)
	if _, _, ok := impactFingerprintWithGoWork(root, cfg, invs, time.Now().Add(10*time.Second), nil, nil); ok {
		t.Fatal("expected custom GOWORK to fail closed")
	}
	if mode, _ := config.GoWorkEnvState(root); mode != config.GoWorkModeCustom {
		t.Fatalf("mode = %v, want custom", mode)
	}
}

func runGitInTest(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}
