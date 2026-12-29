package git

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type indexSig struct {
	existed bool
	size    int64
	modTime int64
	ctime   int64
	ino     uint64
}

func statIndexFile(path string) (indexSig, bool) {
	if path == "" {
		return indexSig{}, false
	}
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return indexSig{existed: false}, true
	}
	if err != nil || !info.Mode().IsRegular() {
		return indexSig{}, false
	}
	ctime, ino := indexFileIdentity(info)
	return indexSig{
		existed: true,
		size:    info.Size(),
		modTime: info.ModTime().UnixNano(),
		ctime:   ctime,
		ino:     ino,
	}, true
}

func parseStagedPaths(staged []byte) map[string]struct{} {
	set := make(map[string]struct{})
	for _, rec := range bytes.Split(staged, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		_, path, ok := bytes.Cut(rec, []byte{'\t'})
		if ok && len(path) > 0 {
			set[string(path)] = struct{}{}
		}
	}
	return set
}

// WorktreeSnapshotSession reuses a single throwaway index and staged path set
// across the lifetime of one Run() invocation. It preserves WorktreeTreeHash
// semantics: the real index is never written or locked, any real-index mutation
// or unreadable/corrupt index forces a full WorktreeTreeHashForRoot rebuild,
// and any observed tree change invalidates the cached session so subsequent
// calls rebuild cleanly. Always defer Close().
type WorktreeSnapshotSession struct {
	mu           sync.Mutex
	root         string
	gitDir       string
	baseEnv      []string
	tmpDir       string
	indexPath    string
	initialTree  string
	stagedSet    map[string]struct{}
	hasStagedSet bool
	realIdxSig   indexSig
	sigOK        bool
	initialized  bool
	reusable     bool
}

// NewWorktreeSnapshotSession resolves the repository context for target and
// returns a session scoped to one command run.
func NewWorktreeSnapshotSession(target string) *WorktreeSnapshotSession {
	if target == "" {
		return &WorktreeSnapshotSession{}
	}
	ctx := ResolveRepoContext(target)
	if !ctx.InRepo || ctx.Root == "" {
		return &WorktreeSnapshotSession{}
	}
	return NewWorktreeSnapshotSessionWithGitDir(ctx.Root, ctx.GitDir)
}

// NewWorktreeSnapshotSessionWithGitDir constructs a session for an already
// resolved repository toplevel and git dir without spawning rev-parse.
func NewWorktreeSnapshotSessionWithGitDir(root, gitDir string) *WorktreeSnapshotSession {
	return &WorktreeSnapshotSession{
		root:    root,
		gitDir:  gitDir,
		baseEnv: withoutEnv(os.Environ(), "GIT_INDEX_FILE"),
	}
}

// TreeHash computes the worktree tree hash using the session's throwaway index
// when safe, or falls back to a full WorktreeTreeHashForRoot rebuild.
func (s *WorktreeSnapshotSession) TreeHash() (string, bool) {
	if s == nil {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.root == "" {
		return "", false
	}
	if !s.initialized {
		return s.initSnapshotLocked()
	}
	if s.reusable && s.tmpDir != "" && s.indexPath != "" && s.realIndexUnchangedLocked() {
		if tree, ok := s.reuseSnapshotLocked(); ok {
			if s.realIndexUnchangedLocked() {
				if tree != s.initialTree {
					// Invalidate after any observed change so a hypothetical
					// later call rebuilds from the real index (e.g. if a
					// tracked-ignored file was deleted and later recreated).
					s.invalidateLocked()
				}
				return tree, true
			}
		}
	}
	s.invalidateLocked()
	return WorktreeTreeHashForRoot(s.root)
}

// HasVisibleFiles reports whether every requested repo-relative path is
// tracked in the snapshot's initial index while the real index remains
// unchanged. Returns (false, false) whenever the caller should fall back to
// git.VisibleFiles (e.g. nil/uninitialized session, mutated real index, empty
// input, or any path absent from the index that may be untracked non-ignored).
func (s *WorktreeSnapshotSession) HasVisibleFiles(files []string) (bool, bool) {
	if s == nil || len(files) == 0 {
		return false, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasStagedSet || !s.reusable || !s.realIndexUnchangedLocked() {
		return false, false
	}
	for _, name := range files {
		if name == "" {
			return false, false
		}
		if _, ok := s.stagedSet[name]; !ok {
			return false, false
		}
	}
	return true, true
}

// Close removes the session's throwaway index directory. Safe on nil or
// already-closed sessions.
func (s *WorktreeSnapshotSession) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidateLocked()
}

func (s *WorktreeSnapshotSession) realIndexUnchangedLocked() bool {
	if !s.sigOK || s.gitDir == "" {
		return false
	}
	cur, ok := statIndexFile(filepath.Join(s.gitDir, "index"))
	if !ok {
		return false
	}
	return cur == s.realIdxSig
}

func (s *WorktreeSnapshotSession) invalidateLocked() {
	if s.tmpDir != "" {
		_ = os.RemoveAll(s.tmpDir)
		s.tmpDir = ""
	}
	s.indexPath = ""
	s.stagedSet = nil
	s.hasStagedSet = false
	s.reusable = false
	s.sigOK = false
}

func (s *WorktreeSnapshotSession) initSnapshotLocked() (string, bool) {
	s.initialized = true
	if s.gitDir == "" {
		if dir, ok := Dir(s.root); ok {
			s.gitDir = dir
		}
	}
	var preSig indexSig
	preOK := false
	if s.gitDir != "" {
		preSig, preOK = statIndexFile(filepath.Join(s.gitDir, "index"))
	}
	staged, _, err := run(s.root, s.baseEnv, "ls-files", "--stage", "-z", "--full-name")
	if err != nil {
		return "", false
	}
	var postSig indexSig
	postOK := false
	if s.gitDir != "" {
		postSig, postOK = statIndexFile(filepath.Join(s.gitDir, "index"))
	}
	tmp, err := os.MkdirTemp("", "dfs-index-")
	if err != nil {
		return "", false
	}
	indexPath := filepath.Join(tmp, "index")
	env := append(append([]string(nil), s.baseEnv...), "GIT_INDEX_FILE="+indexPath)
	if len(staged) > 0 {
		if _, ok := runSnapshotGit(s.root, env, staged, "update-index", "-z", "--index-info"); !ok {
			_ = os.RemoveAll(tmp)
			return "", false
		}
	}
	if _, ok := runSnapshotGit(s.root, env, nil, "add", "-A"); !ok {
		_ = os.RemoveAll(tmp)
		return "", false
	}
	out, ok := runSnapshotGit(s.root, env, nil, "write-tree")
	tree := strings.TrimSpace(string(out))
	if !ok || tree == "" {
		_ = os.RemoveAll(tmp)
		return "", false
	}
	if preOK && postOK && preSig == postSig {
		s.tmpDir = tmp
		s.indexPath = indexPath
		s.initialTree = tree
		s.realIdxSig = preSig
		s.sigOK = true
		s.reusable = true
		s.stagedSet = parseStagedPaths(staged)
		s.hasStagedSet = true
	} else {
		_ = os.RemoveAll(tmp)
	}
	return tree, true
}

func (s *WorktreeSnapshotSession) reuseSnapshotLocked() (string, bool) {
	env := append(append([]string(nil), s.baseEnv...), "GIT_INDEX_FILE="+s.indexPath)
	if _, ok := runSnapshotGit(s.root, env, nil, "add", "-A"); !ok {
		return "", false
	}
	out, ok := runSnapshotGit(s.root, env, nil, "write-tree")
	tree := strings.TrimSpace(string(out))
	if !ok || tree == "" {
		return "", false
	}
	return tree, true
}
