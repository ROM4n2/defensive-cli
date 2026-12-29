//go:build !windows && !linux

package git

import "os"

func indexFileIdentity(info os.FileInfo) (int64, uint64) {
	return info.ModTime().UnixNano(), 0
}
