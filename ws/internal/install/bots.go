package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/hcx"
)

// Hold the lock across replacement of the release folder and its links.
func stopBots(ctx context.Context, p Paths) (func(), error) {
	f, err := os.OpenFile(filepath.Join(BotsDir(p.Home), "state/daemon.lock"), os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return func() {}, nil
	}
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == syscall.EWOULDBLOCK {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		hc := hcx.Client{}
		terms, listErr := hc.List(ctx)
		if listErr != nil {
			f.Close()
			return nil, listErr
		}
		for _, t := range terms {
			if t.State == "live" && !strings.Contains(t.Address, "/") && t.Labels["herdr.bots"] == "daemon" {
				if err := hc.Kill(ctx, t.Address); err != nil {
					f.Close()
					return nil, err
				}
			}
		}
		err = bothist.Flock(ctx, f)
	}
	if err == nil {
		_, err = fmt.Fprintln(f, os.Getpid())
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}
