package hcx

import (
	"context"
	"encoding/json"
	"io"
)

// Event is a snapshot or a notification from hc events.
// For a turn, Data.State and Data.Turn describe the same transition.
type Event struct {
	Method    string // snapshot, event, heartbeat or missed
	Seq       uint64
	Terminals []Terminal // snapshot and missed
	Terminal  string
	Type      string
	Data      Terminal // only the fields reported by this event
}

// Events reads one subscription, closes out and returns io.EOF on a clean end.
func (c Client) Events(ctx context.Context, out chan<- Event) error {
	defer close(out)
	return c.run(ctx, nil, func(r io.Reader) error {
		dec := json.NewDecoder(r)
		for {
			var row struct {
				Event
				Params *Event
			}
			if err := dec.Decode(&row); err != nil {
				return err
			}
			e := row.Event
			if row.Params == nil {
				e.Method = "snapshot"
			} else {
				e = *row.Params
				e.Method = row.Method
			}
			select {
			case out <- e:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}, "events", "--json")
}
