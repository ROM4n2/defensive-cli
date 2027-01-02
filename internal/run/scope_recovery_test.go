package run

import (
	"strings"
	"testing"
	"time"

	"github.com/ROM4n2/defensive-cli/v5/internal/process"
	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
	"github.com/ROM4n2/defensive-cli/v5/internal/testplan"
)

func TestScopeRecoveryRejectsCachedGoPackageEvidence(t *testing.T) {
	runTestParallel(t)
	proc := process.Result{
		Argv: []string{"go", "test", "-json", "./..."},
		Stdout: strings.Join([]string{
			`{"Action":"run","Package":"pkg","Test":"TestReal"}`,
			`{"Action":"pass","Package":"pkg","Test":"TestReal"}`,
			`{"Action":"output","Package":"pkg","Output":"ok  pkg (cached)\n"}`,
			`{"Action":"pass","Package":"pkg"}`,
		}, "\n"),
	}
	if got := scopeRecoveryCacheFailure(Options{}, proc); got != nil {
		t.Fatalf("ordinary native evidence policy changed: %+v", got)
	}
	if got := scopeRecoveryCacheFailure(Options{scopeRecovery: true}, proc); got == nil || got.ExitCode != 1 {
		t.Fatalf("cached verdict could restore prior failed scope: %+v", got)
	}
	proc.Stdout = strings.ReplaceAll(proc.Stdout, "(cached)", "0.012s")
	if got := scopeRecoveryCacheFailure(Options{scopeRecovery: true}, proc); got != nil {
		t.Fatalf("real executed evidence blocked: %+v", got)
	}
}

func TestScopeRecoveryBypassesOtherReuseButPreservesTargetAndAcceptance(t *testing.T) {
	runTestParallel(t)
	dir := t.TempDir()
	if err := storage.MarkScopeBaselineInvalidated(dir); err != nil {
		t.Fatal(err)
	}
	full := testplan.Plan{Label: "all", Argv: []string{"opaque-test-runner"}}
	if got := prepareScopeRecovery(Options{}, dir, dir, full, time.Time{}); !got.scopeRecovery || !got.Fresh {
		t.Fatalf("failed ordinary baseline did not bypass reuse: %+v", got)
	}
	target := "pkg"
	for _, options := range []Options{{Acceptance: true}, {Target: &target}} {
		if got := prepareScopeRecovery(options, dir, dir, full, time.Time{}); got.scopeRecovery || got.Fresh {
			t.Fatalf("independent or targeted run changed: %+v", got)
		}
	}
	full.Label = "fast"
	if got := prepareScopeRecovery(Options{}, dir, dir, full, time.Time{}); got.scopeRecovery || got.Fresh {
		t.Fatalf("fast run changed: %+v", got)
	}
}
