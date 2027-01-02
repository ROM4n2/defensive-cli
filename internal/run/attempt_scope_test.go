package run

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/storage"
)

const scopeMarkerName = "dfs-scope-invalidated"

func TestFailedAttemptScopeBarrierLifecycle(t *testing.T) {
	runTestParallel(t)
	dir := t.TempDir()
	marker := filepath.Join(dir, scopeMarkerName)
	prior := storage.Record{TreeHash: "historic", Target: "all", VerifiedAt: "stamp", AcceptanceKey: "independent"}
	if err := storage.Save(storage.StatePath(dir), prior); err != nil {
		t.Fatal(err)
	}
	attempt := storage.Attempt{Tree: "failed"}
	if err := storage.SaveAttempt(dir, attempt); err != nil {
		t.Fatal(err)
	}
	if err := recoverAttempt(dir); err != nil {
		t.Fatal(err)
	}
	if got := storage.Load(storage.StatePath(dir)); !reflect.DeepEqual(got, prior) {
		t.Fatalf("historical ordinary/independent acceptance evidence changed: %+v", got)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("ordinary recovery did not invalidate scope baseline: %v", err)
	}
	for _, item := range []struct {
		name    string
		attempt storage.Attempt
		result  Result
	}{
		{"targeted success", attempt, Result{Kind: KindTargeted, Scope: "pkg"}},
		{"acceptance success", storage.Attempt{Tree: "failed", AcceptanceKey: "acceptance"}, Result{Kind: KindVerifiedRepository, Scope: "acceptance"}},
		{"acceptance failure", storage.Attempt{Tree: "failed", AcceptanceKey: "acceptance"}, blocked("failed", "fix")},
		{"reused full", attempt, Result{Kind: KindReused, Scope: "all"}},
		{"partial impact", attempt, Result{Kind: KindVerified, Scope: "impact:1/3"}},
		{"changed tree", attempt, changedTreeResult("", "changed", "retry")},
	} {
		t.Run(item.name, func(t *testing.T) {
			if err := storage.SaveAttempt(dir, item.attempt); err != nil {
				t.Fatal(err)
			}
			finishAttempt(dir, item.attempt, &item.result)
			if _, err := os.Stat(marker); err != nil {
				t.Fatalf("non-full result cleared scope barrier: %v", err)
			}
		})
	}
	if err := storage.SaveAttempt(dir, attempt); err != nil {
		t.Fatal(err)
	}
	full := Result{Kind: KindVerified, Scope: "all"}
	finishAttempt(dir, attempt, &full)
	if full.ExitCode != 0 {
		t.Fatalf("positive full verification did not settle: %+v", full)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("positive full verification did not clear scope barrier: %v", err)
	}
}

func TestScopeBarrierWriteFailureRetainsPendingAttempt(t *testing.T) {
	runTestParallel(t)
	dir := t.TempDir()
	marker := filepath.Join(dir, scopeMarkerName)
	if err := os.Mkdir(marker, 0o700); err != nil {
		t.Fatal(err)
	}
	attempt := storage.Attempt{Tree: "matching"}
	if err := storage.SaveAttempt(dir, attempt); err != nil {
		t.Fatal(err)
	}
	if err := recoverAttempt(dir); err == nil {
		t.Fatal("ordinary attempt settled even though the scope barrier could not be written")
	}
	if got, err := storage.ReadAttempt(dir); err != nil || got != attempt {
		t.Fatalf("pending intent must survive scope barrier failure: %+v %v", got, err)
	}
	if err := storage.RequireSettled(dir); err == nil {
		t.Fatal("unsettled intent would allow Stop")
	}
}
