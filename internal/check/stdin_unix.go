//go:build !windows

package check

import (
	"syscall"
	"time"
	"unsafe"
)

func readPipeUntil(fd uintptr, timeout time.Duration) []byte {
	var set syscall.FdSet
	fdsBytes := unsafe.Slice((*byte)(unsafe.Pointer(&set)), unsafe.Sizeof(set))
	if int(fd) < 0 || int(fd) >= len(fdsBytes)*8 {
		return nil
	}

	deadline := time.Now().Add(max(timeout, 0))
	buf := make([]byte, 4096)
	var out []byte
	for {
		remaining := time.Until(deadline)
		if remaining < 0 {
			remaining = 0
		}
		set = syscall.FdSet{}
		fdsBytes[int(fd)/8] |= 1 << (uint(fd) % 8)
		tv := syscall.NsecToTimeval(remaining.Nanoseconds())
		nready, selErr := syscall.Select(int(fd)+1, &set, nil, nil, &tv)
		if selErr != nil {
			if selErr == syscall.EINTR && time.Until(deadline) > 0 {
				continue
			}
			break
		}
		if nready <= 0 {
			break
		}
		n, readErr := syscall.Read(int(fd), buf)
		if n > 0 {
			out = append(out, buf[:n]...)
		}
		if readErr != nil || n == 0 {
			break
		}
	}
	return out
}
