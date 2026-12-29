//go:build windows

package git

import (
	"os"
	"syscall"
)

func indexFileIdentity(info os.FileInfo) (int64, uint64) {
	data, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok {
		return 0, 0
	}
	return data.CreationTime.Nanoseconds(), 0
}
