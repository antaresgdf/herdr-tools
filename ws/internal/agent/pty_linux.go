package agent

import (
	"fmt"
	"syscall"
	"unsafe"
)

func unlockPTY(fd uintptr) (string, error) {
	var n uint32
	for _, op := range []uintptr{syscall.TIOCSPTLCK, syscall.TIOCGPTN} {
		if _, _, err := syscall.Syscall(syscall.SYS_IOCTL, fd, op, uintptr(unsafe.Pointer(&n))); err != 0 {
			return "", err
		}
	}
	return fmt.Sprintf("/dev/pts/%d", n), nil
}
