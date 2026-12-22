package git

import (
	"bytes"
	"os/exec"
	"strconv"
	"strings"
)

func runInput(dir string, input []byte, args ...string) ([]byte, []byte, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

func nulList(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	tokens := strings.Split(string(raw), "\x00")
	items := make([]string, 0, len(tokens))
	for _, token := range tokens {
		if token == "" {
			continue
		}
		items = append(items, strings.ToValidUTF8(token, "\uFFFD"))
	}
	return items
}

// StagedPaths returns the working index's added/copied/modified/renamed paths.
func StagedPaths(target string) ([]string, bool) {
	out, _, err := run(target, nil, "diff", "--cached", "--name-only", "-z", "--diff-filter=ACMR")
	if err != nil {
		return nil, false
	}
	return nulList(out), true
}

// TrackedPaths returns every path in the index.
func TrackedPaths(target string) ([]string, bool) {
	out, _, err := run(target, nil, "ls-files", "-z")
	if err != nil {
		return nil, false
	}
	return nulList(out), true
}

// LsFilesText returns plain `git ls-files -- <paths...>` output.
func LsFilesText(target string, paths ...string) (string, bool) {
	args := []string{"ls-files", "--"}
	args = append(args, paths...)
	out, _, err := run(target, nil, args...)
	return string(out), err == nil
}

// LsFilesZ returns NUL-separated `git ls-files -z -- <paths...>` paths.
func LsFilesZ(target string, paths ...string) ([]string, bool) {
	args := []string{"ls-files", "-z", "--"}
	args = append(args, paths...)
	out, _, err := run(target, nil, args...)
	if err != nil {
		return nil, false
	}
	return nulList(out), true
}

func IsIgnored(target, rel string) bool {
	_, _, err := run(target, nil, "check-ignore", "-q", "--", rel)
	return err == nil
}

func ConfigGet(target, key string) string {
	out, _, _ := run(target, nil, "config", "--get", key)
	return strings.TrimSpace(string(out))
}

func IsInsideWorkTree(target string) bool {
	_, _, err := run(target, nil, "rev-parse", "--is-inside-work-tree")
	return err == nil
}

// CatFileBatch resolves ":(path)" revisions from the index via one batch process.
func CatFileBatch(target string, paths []string) (map[string][]byte, bool) {
	result := make(map[string][]byte, len(paths))
	if len(paths) == 0 {
		return result, true
	}
	var input bytes.Buffer
	for _, rel := range paths {
		input.WriteByte(':')
		input.WriteString(rel)
		input.WriteByte('\n')
	}
	out, _, err := runInput(target, input.Bytes(), "cat-file", "--batch")
	if err != nil {
		return nil, false
	}
	pos := 0
	for _, rel := range paths {
		newline := bytes.IndexByte(out[pos:], '\n')
		if newline < 0 {
			continue
		}
		header := strings.Fields(string(out[pos : pos+newline]))
		pos += newline + 1
		if len(header) < 3 {
			continue
		}
		size, convErr := strconv.Atoi(header[2])
		if convErr != nil || size < 0 {
			continue
		}
		if pos+size > len(out) {
			continue
		}
		data := make([]byte, size)
		copy(data, out[pos:pos+size])
		result[rel] = data
		pos += size
		if pos < len(out) && out[pos] == '\n' {
			pos++
		}
	}
	return result, true
}

// CheckAttrEOL returns the eol attribute value for each requested path.
func CheckAttrEOL(target string, paths []string) (map[string]string, bool) {
	result := make(map[string]string, len(paths))
	if len(paths) == 0 {
		return result, true
	}
	var input bytes.Buffer
	for _, rel := range paths {
		input.WriteString(rel)
		input.WriteByte(0)
	}
	input.WriteByte(0)
	out, _, err := runInput(target, input.Bytes(), "check-attr", "--stdin", "-z", "eol")
	if err != nil {
		return nil, false
	}
	parts := strings.Split(string(out), "\x00")
	for index := 0; index+2 < len(parts); index += 3 {
		result[parts[index]] = parts[index+2]
	}
	return result, true
}

func HeadFullSHA(target string) (string, bool) {
	out, _, err := run(target, nil, "rev-parse", "HEAD")
	if err != nil {
		return "", false
	}
	value := strings.TrimSpace(string(out))
	if len(value) < 7 {
		return "", false
	}
	return value, true
}

func HeadShortSHA(target string) string {
	out, _, err := run(target, nil, "rev-parse", "--short", "HEAD")
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

func ResolveCommit(target, ref string) (string, bool) {
	out, _, err := run(target, nil, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return "", false
	}
	value := strings.TrimSpace(string(out))
	if value == "" {
		return "", false
	}
	return value, true
}

func IsAncestor(target, base, head string) bool {
	_, _, err := run(target, nil, "merge-base", "--is-ancestor", base, head)
	return err == nil
}

func CommitExists(target, ref string) bool {
	_, _, err := run(target, nil, "cat-file", "-e", ref+"^{commit}")
	return err == nil
}

func CountCommits(target, revRange string) (int, string, bool) {
	out, errOut, err := run(target, nil, "rev-list", "--count", revRange)
	if err != nil {
		return 0, strings.TrimSpace(string(errOut)), false
	}
	trimmed := strings.TrimSpace(string(out))
	if trimmed == "" {
		return 0, "", true
	}
	value, convErr := strconv.Atoi(trimmed)
	if convErr != nil {
		return 0, "", false
	}
	return value, "", true
}

func ShowFile(target, spec string) ([]byte, bool) {
	out, _, err := run(target, nil, "show", spec)
	if err != nil {
		return nil, false
	}
	return out, true
}

type TreeEntry struct {
	Mode string
	Kind string
	OID  string
	Rel  string
}

// LsTree lists a commit snapshot recursively in raw path order.
func LsTree(target, sha string) ([]TreeEntry, bool) {
	out, _, err := run(target, nil, "ls-tree", "-rz", "--full-tree", sha)
	if err != nil {
		return nil, false
	}
	entries := make([]TreeEntry, 0)
	for _, raw := range bytes.Split(out, []byte{0}) {
		if len(raw) == 0 {
			continue
		}
		tab := bytes.IndexByte(raw, '\t')
		if tab < 0 {
			continue
		}
		fields := strings.Fields(string(raw[:tab]))
		if len(fields) < 3 {
			continue
		}
		entries = append(entries, TreeEntry{
			Mode: fields[0],
			Kind: fields[1],
			OID:  fields[2],
			Rel:  string(raw[tab+1:]),
		})
	}
	return entries, true
}

// CatFileBlobs resolves the given blob object ids via one batch process.
func CatFileBlobs(target string, oids []string) (map[string][]byte, bool) {
	result := make(map[string][]byte, len(oids))
	if len(oids) == 0 {
		return result, true
	}
	var input bytes.Buffer
	for _, oid := range oids {
		input.WriteString(oid)
		input.WriteByte('\n')
	}
	out, _, err := runInput(target, input.Bytes(), "cat-file", "--batch")
	if err != nil {
		return nil, false
	}
	pos := 0
	for _, oid := range oids {
		newline := bytes.IndexByte(out[pos:], '\n')
		if newline < 0 {
			return nil, false
		}
		header := strings.Fields(string(out[pos : pos+newline]))
		pos += newline + 1
		if len(header) != 3 || header[1] != "blob" {
			return nil, false
		}
		size, convErr := strconv.Atoi(header[2])
		if convErr != nil || size < 0 || pos+size > len(out) {
			return nil, false
		}
		data := make([]byte, size)
		copy(data, out[pos:pos+size])
		result[oid] = data
		pos += size
		if pos < len(out) && out[pos] == '\n' {
			pos++
		}
	}
	return result, true
}
