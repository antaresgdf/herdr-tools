package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"herdr-tools/ws/internal/botrun"
)

var (
	ErrInvalidAnswers = errors.New("check the answers to the open question")
	ErrStale          = errors.New("chat action is no longer available")
	ErrUnavailable    = errors.New("Bots daemon unavailable")
)

type control struct {
	botrun.Address
	Action     string              `json:"action"`
	QuestionID string              `json:"questionId,omitempty"`
	MessageID  string              `json:"messageId,omitempty"`
	Answers    map[string][]string `json:"answers,omitempty"`
	reply      chan error
	ctx        context.Context
}

func Ping(ctx context.Context, root string) error {
	return (control{Action: "ping"}).call(ctx, root)
}

func Wake(ctx context.Context, root string) error {
	return (control{Action: "wake"}).call(ctx, root)
}

func Stop(ctx context.Context, root string, a botrun.Address) error {
	return (control{Address: a, Action: "stop"}).call(ctx, root)
}

func Answer(ctx context.Context, root string, a botrun.Address, questionID string, answers map[string][]string) error {
	return (control{Address: a, Action: "answer", QuestionID: questionID, Answers: answers}).call(ctx, root)
}

// Add hands a queued message to the running turn instead of waiting for the next one.
func Add(ctx context.Context, root string, a botrun.Address, messageID string) error {
	return (control{Address: a, Action: "add", MessageID: messageID}).call(ctx, root)
}

const controlTimeout = 5 * time.Second

// Darwin's sockaddr_un holds only 104 bytes. Bind and dial the same inode.
func socketName(root string) (string, func(), error) {
	state := filepath.Join(root, "state")
	path := filepath.Join(state, "daemon.sock")
	if len(path) < 104 {
		return path, func() {}, nil
	}
	dir, err := os.MkdirTemp("/tmp", "bots-")
	if err != nil {
		return "", nil, err
	}
	clean := func() { os.RemoveAll(dir) }
	if err = os.Symlink(state, filepath.Join(dir, "s")); err != nil {
		clean()
		return "", nil, err
	}
	return filepath.Join(dir, "s/daemon.sock"), clean, nil
}

func (c control) call(ctx context.Context, root string) error {
	name, clean, err := socketName(root)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, controlTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", name)
	clean()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	var result string
	if err = json.NewEncoder(conn).Encode(c); err == nil {
		err = json.NewDecoder(conn).Decode(&result)
	}
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	switch result {
	case "ok":
		return nil
	case "invalid":
		return ErrInvalidAnswers
	case "stale":
		return ErrStale
	default:
		return ErrUnavailable
	}
}

func (d *server) listen(ctx context.Context) (func(), error) {
	path := filepath.Join(d.Root, "state/daemon.sock")
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s is not a socket", path)
		}
		if err = os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	name, clean, err := socketName(d.Root)
	if err != nil {
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: name, Net: "unix"})
	clean()
	if err != nil {
		return nil, err
	}
	listener.SetUnlinkOnClose(false)
	var wg sync.WaitGroup
	closeAll := func() {
		listener.Close()
		os.Remove(path)
		wg.Wait()
	}
	if err = os.Chmod(path, 0600); err != nil {
		closeAll()
		return nil, err
	}
	wg.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			wg.Go(func() {
				defer conn.Close()
				ctx, cancel := context.WithTimeout(ctx, controlTimeout)
				defer cancel()
				deadline, _ := ctx.Deadline()
				conn.SetDeadline(deadline)
				stop := context.AfterFunc(ctx, func() { conn.Close() })
				defer stop()
				c := control{ctx: ctx, reply: make(chan error, 1)}
				if json.NewDecoder(io.LimitReader(conn, 1<<20)).Decode(&c) != nil {
					return
				}
				select {
				case d.controls <- c:
				case <-ctx.Done():
					return
				}
				select {
				case <-ctx.Done():
					return
				case err := <-c.reply:
					result := "ok"
					if errors.Is(err, ErrStale) {
						result = "stale"
					} else if errors.Is(err, ErrInvalidAnswers) {
						result = "invalid"
					} else if err != nil {
						result = "failed"
					}
					json.NewEncoder(conn).Encode(result)
				}
			})
		}
	})
	return closeAll, nil
}

func (d *server) dispatch(c control) {
	if h := d.homes[c.Bot]; h != nil {
		if s := h.chats[c.Conversation]; s != nil && s.turn != nil && s.view.CanStop && s.turn.address == c.Address {
			select {
			case s.turn.controls <- c:
				return
			default:
			}
		}
	}
	c.reply <- ErrStale
}
