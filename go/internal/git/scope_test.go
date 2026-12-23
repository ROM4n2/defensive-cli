package git

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

func TestChangedPathsWithRenamesCollectsAllWorktreeChanges(t *testing.T) {
	repo := thRepo(t)
	thWrite(t, repo, "staged.txt", "staged base\n")
	thWrite(t, repo, "deleted.txt", "delete me\n")
	thWrite(t, repo, "oldname.txt", "rename me unique content\n")
	thWrite(t, repo, "tracked.txt", "tracked base\n")
	thWrite(t, repo, "backend/app.go", "package backend\n")
	thCommitAll(t, repo, "seed files")
	thAddExclude(t, repo, "/.pi/tasks/")

	thWrite(t, repo, "staged.txt", "staged change\n")
	thGit(t, repo, "add", "staged.txt")
	thWrite(t, repo, "tracked.txt", "tracked change\n")
	if err := os.Remove(filepath.Join(repo, "deleted.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repo, "backend", "app.go")); err != nil {
		t.Fatal(err)
	}
	thGit(t, repo, "mv", "oldname.txt", "newname.txt")
	thWrite(t, repo, "untracked new.txt", "new file\n")
	thWrite(t, repo, ".pi/tasks/session-1/task.output", "ignored host artifact\n")

	paths, ok := ChangedPathsWithRenames(repo)
	if !ok {
		t.Fatal("ChangedPathsWithRenames must succeed on a repo with HEAD")
	}
	want := []string{
		"backend/app.go",
		"deleted.txt",
		"newname.txt",
		"oldname.txt",
		"staged.txt",
		"tracked.txt",
		"untracked new.txt",
	}
	sort.Strings(want)
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("paths = %v, want %v", paths, want)
	}
}

func TestChangedPathsWithRenamesFailsWithoutHeadOrGit(t *testing.T) {
	empty := t.TempDir()
	thGit(t, empty, "init", "-q", "-b", "main")
	thWrite(t, empty, "draft.txt", "unborn\n")
	if paths, ok := ChangedPathsWithRenames(empty); ok || paths != nil {
		t.Fatalf("unborn repo must fail closed, got paths=%v ok=%v", paths, ok)
	}
	if paths, ok := ChangedPathsWithRenames(t.TempDir()); ok || paths != nil {
		t.Fatalf("non-git dir must fail closed, got paths=%v ok=%v", paths, ok)
	}
}
