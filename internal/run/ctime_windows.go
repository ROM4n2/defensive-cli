//go:build windows

package run

import (
	"os"
	"syscall"
)

func fileCtime(info os.FileInfo) int64 {
	data, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok {
		return 0
	}
	return data.CreationTime.Nanoseconds()
}
