//go:build windows

package check

import (
	"syscall"
	"time"
	"unsafe"
)

const winFileTypePipe = 3

var procPeekNamedPipe = syscall.NewLazyDLL("kernel32.dll").NewProc("PeekNamedPipe")

func readPipeUntil(fd uintptr, timeout time.Duration) []byte {
	handle := syscall.Handle(fd)
	fileType, err := syscall.GetFileType(handle)
	if err != nil || fileType != winFileTypePipe {
		return nil
	}

	deadline := time.Now().Add(max(timeout, 0))
	buf := make([]byte, 4096)
	var out []byte
	for {
		var avail uint32
		r1, _, _ := procPeekNamedPipe.Call(
			fd, 0, 0, 0,
			uintptr(unsafe.Pointer(&avail)),
			0,
		)
		ok := r1 != 0
		if ok && avail > 0 {
			n := int(avail)
			if n > len(buf) {
				n = len(buf)
			}
			readN, readErr := syscall.Read(handle, buf[:n])
			if readN > 0 {
				out = append(out, buf[:readN]...)
			}
			if readErr != nil || readN == 0 {
				break
			}
			continue
		}
		if !ok {
			// ERROR_BROKEN_PIPE means EOF; any other peek failure also avoids blocking.
			break
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		poll := 10 * time.Millisecond
		if remaining < poll {
			poll = remaining
		}
		time.Sleep(poll)
	}
	return out
}
