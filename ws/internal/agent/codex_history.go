package agent

import (
	"context"
	"errors"
)

// History reads newest turns first. Items are ordered within their own turn.
// An expected turn must be present before its result can be used for recovery.
func (p *codexProcess) History(ctx context.Context, ref SessionRef, expected, cursor string) (HistoryPage, error) {
	if ref.ID != p.session.ID || ref.Agent != p.session.Agent || ref.Provider != "" && ref.Provider != p.session.Provider {
		return HistoryPage{}, errors.New("history belongs to a different session")
	}
	args := params{"threadId": ref.ID, "sortDirection": "desc", "limit": 1}
	for {
		if cursor != "" {
			args["cursor"] = cursor
		}
		var page struct {
			Data       []codexTurn
			NextCursor string
		}
		if err := p.call(ctx, "thread/turns/list", args, &page); err != nil {
			return HistoryPage{}, err
		}
		result := HistoryPage{Next: page.NextCursor}
		for _, turn := range page.Data {
			if expected != "" && turn.ID != expected {
				continue
			}
			if turn.ID == "" {
				return HistoryPage{}, errors.New("turn missing id")
			}
			row, err := p.historyTurn(ctx, turn)
			if err != nil {
				return HistoryPage{}, err
			}
			result.Turns = append(result.Turns, row)
		}
		if expected == "" || len(result.Turns) > 0 {
			return result, nil
		}
		if page.NextCursor == "" {
			return HistoryPage{}, errors.New("expected turn missing from history")
		}
		cursor = page.NextCursor
	}
}

func (p *codexProcess) historyTurn(ctx context.Context, t codexTurn) (HistoryTurn, error) {
	args := params{"threadId": p.session.ID, "turnId": t.ID, "sortDirection": "asc"}
	row := HistoryTurn{NativeTurn: t.ID, Status: t.Status}
	var answer codexAnswer
	for {
		var page struct {
			Data []struct {
				TurnID string
				Item   codexItem
			}
			NextCursor string
		}
		if err := p.call(ctx, "thread/items/list", args, &page); err != nil {
			return HistoryTurn{}, err
		}
		for _, entry := range page.Data {
			if entry.TurnID != t.ID {
				return HistoryTurn{}, errors.New("history item does not match turn")
			}
			if entry.Item.Type == "userMessage" && entry.Item.ClientID != "" {
				row.Added = append(row.Added, entry.Item.ClientID)
			}
			e := entry.Item.event(false, &answer)
			if e.Kind != "" {
				e.Session, e.NativeTurn = p.session, t.ID
				row.Items = append(row.Items, e)
			}
		}
		if page.NextCursor == "" {
			break
		}
		args["cursor"] = page.NextCursor
	}
	row.Result = t.result(answer)
	row.Result.Session = p.session
	p.readReset(&row.Result)
	return row, nil
}
