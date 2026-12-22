//go:build !windows && !linux

package run

import "os"

func fileCtime(info os.FileInfo) int64 {
	return info.ModTime().UnixNano()
}
