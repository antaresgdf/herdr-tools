package herdr

import (
	"context"
	"fmt"
	"io"
	"time"

	"herdr-tools/ws/internal/hcx"
)

const silence = 45 * time.Second

// Watch closes out after cancellation and the exit of the last hc process.
func Watch(ctx context.Context, client hcx.Client, out chan<- Update) {
	defer close(out)
	for ctx.Err() == nil {
		sub, cancel := context.WithCancel(ctx)
		events := make(chan hcx.Event)
		done := make(chan error)
		go func() { done <- client.Events(sub, events) }()
		err := follow(ctx, events, out)
		cancel()
		if result := <-done; err == io.EOF {
			err = result
		}
		if err == nil || ctx.Err() != nil {
			continue
		}
		select {
		case out <- Update{Err: err}:
		case <-ctx.Done():
			return
		}
		// Avoid a busy loop while hc is unavailable.
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
			return
		}
	}
}

func follow(ctx context.Context, events <-chan hcx.Event, out chan<- Update) error {
	timer := time.NewTimer(silence)
	defer timer.Stop()
	var terms map[string]hcx.Terminal
	var seq uint64
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return fmt.Errorf("hc events: no data for %s", silence)
		case e, ok := <-events:
			if !ok {
				return io.EOF
			}
			timer.Reset(silence)
			if e.Method == "event" && e.Seq <= seq {
				continue
			}
			u, ok := update(terms, e)
			if !ok {
				continue
			}
			terms, seq = u.Terminals, e.Seq
			select {
			case out <- u:
			case <-ctx.Done():
				return ctx.Err()
			}
			if e.Method == "missed" {
				return nil
			}
		}
	}
}
