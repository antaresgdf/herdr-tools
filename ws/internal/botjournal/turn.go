package botjournal

import (
	"context"
	"maps"

	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botrun"
)

// Snapshot is the journal part of the daemon's state.json.
type Snapshot struct {
	MainConversation string                  `json:"mainConversation,omitempty"`
	Conversations    map[string]Conversation `json:"conversations,omitempty"`
	Journal          Position                `json:"journal"`
}

// Advance returns a new snapshot at the end of a batch from Read.
func (s Snapshot) Advance(events []Event, end Position) Snapshot {
	s.Journal = end
	s.Conversations = maps.Clone(s.Conversations)
	for _, e := range events {
		if e.Conversation != "" {
			s.apply(e)
		}
	}
	return s
}

type NoRunError = botrun.NoRunError

func Reply(ctx context.Context, b bot.Bot, getenv func(string) string, files []string) error {
	a, err := botrun.ToolAddress(getenv)
	if err != nil {
		return err
	}
	if a.Bot != b.ID {
		return NoRunError{}
	}
	return (botrun.Run{Bot: a.Bot, Conversation: a.Conversation, ID: a.Run, Attempt: a.Attempt}).Attach(ctx, b, files)
}
