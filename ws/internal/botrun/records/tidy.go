package records

import "time"

type Cursor struct {
	At     time.Time `json:"at"`
	Key    string    `json:"key"`
	Offset int       `json:"offset,omitempty"` // body runes consumed in a partial record
	Part   int       `json:"part,omitempty"`
}

type Through struct {
	Pair Cursor `json:"pair,omitzero"`
	Run  Cursor `json:"run,omitzero"`
	Undo Cursor `json:"undo,omitzero"`
}

type Review struct {
	Verdict string `json:"verdict"`
	Summary string `json:"summary"`
	Soul    string `json:"soul"`
}

type Size struct {
	Chars int `json:"chars"`
	Lines int `json:"lines"`
}

type Tidy struct {
	Cut       Through   `json:"cut,omitzero"`
	Run       string    `json:"run"`
	StartedAt time.Time `json:"startedAt"`
	At        time.Time `json:"at,omitzero"`
	Status    string    `json:"status"`
	Reason    string    `json:"reason,omitempty"`
	LimitNote string    `json:"limitNote,omitempty"`
	Through   Through   `json:"through"`
	Before    Size      `json:"before"`
	After     Size      `json:"after"`
	History   string    `json:"history,omitempty"`
	Review    Review    `json:"review,omitzero"`
	Warning   bool      `json:"warning,omitempty"`
}
