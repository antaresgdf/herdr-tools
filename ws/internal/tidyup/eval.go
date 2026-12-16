//go:build botevals

package tidyup

import (
	"context"

	"herdr-tools/ws/internal/bothist"
)

// Evaluate runs both prompts even for empty input. The caller owns the temporary home.
func Evaluate(ctx context.Context, s Snapshot) (dir, writer, final string, err error) {
	input, _ := s.material()
	d := Draft{paths: s.Bot.Paths}
	if err = d.passes(ctx, input, s.Bot.Agent, s.Bot.Tidy.Review); err != nil {
		return d.dir, d.writerDiff, "", err
	}
	final, err = bothist.DraftDiff(ctx, d.paths, d.base, d.dir)
	return d.dir, d.writerDiff, final, err
}
