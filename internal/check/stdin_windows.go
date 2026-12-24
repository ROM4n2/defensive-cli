//go:build windows

package check

import (
	"syscall"
	"time"
	"unsafe"
)

const winFileTypePipe = 3

var procPeekNamedPipe = syscall.NewLazyDLL("kernel32.dll").NewProc("PeekNamedPipe")

func readPipeUntil(fd uintptr, timeout time.Duration) ([]byte, error) {
	handle := syscall.Handle(fd)
	fileType, err := syscall.GetFileType(handle)
	if err != nil {
		return nil, err
	}
	if fileType != winFileTypePipe {
		return nil, syscall.EINVAL
	}

	deadline := time.Now().Add(max(timeout, 0))
	buf := make([]byte, 4096)
	var out []byte
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, syscall.ETIMEDOUT
		}
		var avail uint32
		r1, _, peekErr := procPeekNamedPipe.Call(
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
			if readErr == syscall.ERROR_BROKEN_PIPE {
				return out, nil
			}
			if readErr != nil {
				return nil, readErr
			}
			if readN == 0 {
				return out, nil
			}
			continue
		}
		if !ok {
			// A broken pipe is EOF; every other failure means incomplete input.
			if peekErr == syscall.ERROR_BROKEN_PIPE {
				return out, nil
			}
			return nil, peekErr
		}
		poll := 10 * time.Millisecond
		if remaining < poll {
			poll = remaining
		}
		time.Sleep(poll)
	}
}
