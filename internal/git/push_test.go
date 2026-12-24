package git

import (
	"strings"
	"testing"
)

func TestPushGitFactsAndMoveExemption(t *testing.T) {
	repo := thRepo(t)
	hostLine := "root = 'D:/" + "Users/alice/project'"
	secret := "KEY = 'sk-" + strings.Repeat("F", 28) + "'"

	thWrite(t, repo, "old.py", hostLine+"\n")
	thWrite(t, repo, "notes.txt", "alpha\nbeta\ngamma\ndelta\nepsilon\n")
	thCommitAll(t, repo, "feat: add host path")
	sha1 := thGit(t, repo, "rev-parse", "HEAD")

	thGit(t, repo, "rm", "-q", "old.py")
	thWrite(t, repo, "moved.py", hostLine+"\n")
	thWrite(t, repo, "creds.py", secret+"\n")
	thWrite(t, repo, "notes.txt", "alpha\nbeta\nGAMMA\ndelta\nepsilon\n")
	thCommitAll(t, repo, "refactor: move line and add "+strings.Repeat("Z", 1)+"secret")
	sha2 := thGit(t, repo, "rev-parse", "HEAD")

	shas, ok := RevList(repo, sha1+".."+sha2)
	if !ok || len(shas) != 1 || shas[0] != sha2 {
		t.Fatalf("RevList range = %v, %v; want [%s]", shas, ok, sha2)
	}
	if _, ok := RevList(repo, "no-such-revision..HEAD"); ok {
		t.Fatal("RevList must report failure for invalid range")
	}

	msg, ok := CommitMessagesBatch(repo, []string{sha2, sha1})
	if !ok || !strings.Contains(msg, "refactor: move line") || !strings.Contains(msg, "feat: add host path") {
		t.Fatalf("CommitMessagesBatch unexpected output ok=%v:\n%s", ok, msg)
	}

	diff, ok := CommitDiffZeroContext(repo, sha2)
	if !ok || !strings.Contains(diff, "+++ b/creds.py") || !strings.Contains(diff, "+"+secret) {
		t.Fatalf("CommitDiffZeroContext missing added secret ok=%v:\n%s", ok, diff)
	}
	if !strings.Contains(diff, "-gamma\n+GAMMA\n") || strings.Contains(diff, "\n beta\n") || strings.Contains(diff, "\n delta\n") {
		t.Fatalf("CommitDiffZeroContext must keep zero context lines around the edit:\n%s", diff)
	}

	if !ParentHasLiteralLine(repo, sha2, hostLine) {
		t.Fatal("moved line exists verbatim in parent tree; expected ParentHasLiteralLine=true")
	}
	if ParentHasLiteralLine(repo, sha2, strings.TrimPrefix(secret, "KEY = '")) {
		t.Fatal("newly introduced line must not be exempted by ParentHasLiteralLine")
	}
	rootSHA := thGit(t, repo, "rev-parse", sha1+"~1")
	if ParentHasLiteralLine(repo, rootSHA, "base-A") {
		t.Fatal("root commit has no parent; ParentHasLiteralLine must be false")
	}
}
