package git

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDiffTreePathsReportsChangesAndRenameSides(t *testing.T) {
	repo := thRepo(t)
	thWrite(t, repo, "deleted.txt", "delete me\n")
	thWrite(t, repo, "oldname.txt", "rename me unique content\n")
	thWrite(t, repo, "tracked.txt", "tracked base\n")
	thCommitAll(t, repo, "seed files")
	from := thGit(t, repo, "rev-parse", "HEAD")

	thWrite(t, repo, "tracked.txt", "tracked change\n")
	if err := os.Remove(filepath.Join(repo, "deleted.txt")); err != nil {
		t.Fatal(err)
	}
	thGit(t, repo, "mv", "oldname.txt", "newname.txt")
	thWrite(t, repo, "untracked new.txt", "new file\n")
	thCommitAll(t, repo, "second tree")
	to := thGit(t, repo, "rev-parse", "HEAD")

	paths, ok := DiffTreePaths(repo, from, to)
	if !ok {
		t.Fatal("DiffTreePaths must diff committed trees")
	}
	want := []string{"deleted.txt", "newname.txt", "oldname.txt", "tracked.txt", "untracked new.txt"}
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("paths = %v, want %v", paths, want)
	}
}

func TestDiffTreePathsFailsClosedOnBadInput(t *testing.T) {
	repo := thRepo(t)
	tree := thGit(t, repo, "rev-parse", "HEAD^{tree}")
	if paths, ok := DiffTreePaths(repo, tree, tree); !ok || len(paths) != 0 {
		t.Fatalf("same tree diff = %v ok=%v, want empty success", paths, ok)
	}
	if paths, ok := DiffTreePaths(repo, "", tree); ok || paths != nil {
		t.Fatalf("empty from must fail closed: %v %v", paths, ok)
	}
	if paths, ok := DiffTreePaths(repo, tree, "0000000000000000000000000000000000000000"); ok || paths != nil {
		t.Fatalf("missing tree must fail closed: %v %v", paths, ok)
	}
	if paths, ok := DiffTreePaths(t.TempDir(), tree, tree); ok || paths != nil {
		t.Fatalf("non-git dir must fail closed: %v %v", paths, ok)
	}
}
