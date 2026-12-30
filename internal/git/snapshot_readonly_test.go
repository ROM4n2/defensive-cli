package git

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func listRelFiles(t *testing.T, dir string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(dir, path)
		if relErr != nil {
			return relErr
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir(%s): %v", dir, err)
	}
	sort.Strings(files)
	return files
}

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func seedReadOnlySnapshotRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	runTestGit(t, repo, "init", "-q")
	runTestGit(t, repo, "config", "user.name", "Snapshot Test")
	runTestGit(t, repo, "config", "user.email", "snapshot@example.invalid")
	runTestGit(t, repo, "config", "commit.gpgsign", "false")
	for name, content := range map[string]string{
		"a.txt": "alpha\n",
		"b.txt": "beta\n",
		"c.txt": "gamma\n",
	} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runTestGit(t, repo, "add", "-A")
	runTestGit(t, repo, "commit", "-qm", "seed")
	return repo
}

func TestWorktreeTreeHashReadOnlyParityAndZeroWrites(t *testing.T) {
	assertZeroWriteParity := func(t *testing.T, root string) {
		t.Helper()
		objDir := runTestGit(t, root, "rev-parse", "--git-path", "objects")
		if !filepath.IsAbs(objDir) {
			objDir = filepath.Join(root, objDir)
		}
		gitDir, ok := Dir(root)
		if !ok {
			t.Fatal("cannot resolve git dir")
		}
		indexPath := filepath.Join(gitDir, "index")
		indexBefore, err := os.ReadFile(indexPath)
		if err != nil {
			t.Fatal(err)
		}
		objsBefore := listRelFiles(t, objDir)

		roHash, roOK := WorktreeTreeHashReadOnlyForRoot(root)
		if !roOK || roHash == "" {
			t.Fatal("WorktreeTreeHashReadOnlyForRoot failed")
		}

		objsAfter := listRelFiles(t, objDir)
		if strings.Join(objsBefore, "\n") != strings.Join(objsAfter, "\n") {
			t.Fatalf("objects dir changed!\nbefore: %v\nafter:  %v", objsBefore, objsAfter)
		}
		indexAfter, err := os.ReadFile(indexPath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(indexBefore, indexAfter) {
			t.Fatal("real index was modified by read-only snapshot")
		}

		wantHash, wantOK := WorktreeTreeHashForRoot(root)
		if !wantOK || roHash != wantHash {
			t.Fatalf("hash mismatch: read-only=%q(%v) normal=%q(%v)", roHash, roOK, wantHash, wantOK)
		}
	}

	t.Run("clean repo", func(t *testing.T) {
		repo := seedReadOnlySnapshotRepo(t)
		assertZeroWriteParity(t, repo)
	})

	t.Run("dirty modified untracked staged deleted", func(t *testing.T) {
		repo := seedReadOnlySnapshotRepo(t)
		if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("alpha-modified\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "staged.txt"), []byte("staged-content\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runTestGit(t, repo, "add", "staged.txt")
		if err := os.WriteFile(filepath.Join(repo, "untracked.txt"), []byte("untracked-content\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(repo, "b.txt")); err != nil {
			t.Fatal(err)
		}
		assertZeroWriteParity(t, repo)
	})

	t.Run("linked worktree dirty", func(t *testing.T) {
		repo := seedReadOnlySnapshotRepo(t)
		linked := filepath.Join(t.TempDir(), "wt-ro")
		runTestGit(t, repo, "worktree", "add", "-b", "feat/ro", linked)
		if err := os.WriteFile(filepath.Join(linked, "a.txt"), []byte("wt-modified\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(linked, "wt-new.txt"), []byte("wt-new\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		assertZeroWriteParity(t, linked)
	})

	t.Run("corrupt index fails closed", func(t *testing.T) {
		repo := seedReadOnlySnapshotRepo(t)
		gitDir, ok := Dir(repo)
		if !ok {
			t.Fatal("cannot resolve git dir")
		}
		if err := os.WriteFile(filepath.Join(gitDir, "index"), []byte("not-a-git-index"), 0o644); err != nil {
			t.Fatal(err)
		}
		if hash, ok := WorktreeTreeHashReadOnlyForRoot(repo); ok || hash != "" {
			t.Fatalf("expected fail-closed on corrupt index, got %q (%v)", hash, ok)
		}
	})

	t.Run("empty root fails closed", func(t *testing.T) {
		if hash, ok := WorktreeTreeHashReadOnlyForRoot(""); ok || hash != "" {
			t.Fatalf("expected fail-closed on empty root, got %q (%v)", hash, ok)
		}
	})
}
