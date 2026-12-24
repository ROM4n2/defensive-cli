//go:build !windows

package storage

import (
	"os"
	"syscall"
)

func tryLockReceipt(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}
