package agent

import (
	"bytes"
	"syscall"
	"unsafe"
)

func unlockPTY(fd uintptr) (string, error) {
	var name [128]byte
	for _, op := range []uintptr{syscall.TIOCPTYGRANT, syscall.TIOCPTYUNLK, syscall.TIOCPTYGNAME} {
		if _, _, err := syscall.Syscall(syscall.SYS_IOCTL, fd, op, uintptr(unsafe.Pointer(&name))); err != 0 {
			return "", err
		}
	}
	return string(bytes.TrimRight(name[:], "\x00")), nil
}
