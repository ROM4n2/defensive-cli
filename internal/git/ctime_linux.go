//go:build linux

package git

import (
	"os"
	"syscall"
)

func indexFileIdentity(info os.FileInfo) (int64, uint64) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0
	}
	return stat.Ctim.Sec*1_000_000_000 + stat.Ctim.Nsec, stat.Ino
}
