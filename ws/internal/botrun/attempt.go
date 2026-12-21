package botrun

import (
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
)

type Address struct {
	Bot          string `json:"bot"`
	Conversation string `json:"conversation"`
	Run          string `json:"run"`
	Attempt      int    `json:"attempt"`
}

func (r Run) Address() Address { return Address{r.Bot, r.Conversation, r.ID, r.Attempt} }

func ToolAddress(getenv func(string) string) (Address, error) {
	n, err := strconv.Atoi(getenv("HERDR_ATTEMPT"))
	a := Address{getenv("HERDR_BOT_ID"), getenv("HERDR_CONVERSATION_ID"), getenv("HERDR_RUN_ID"), n}
	if err != nil || n < 1 || a.Bot == "" || a.Conversation == "" || a.Run == "" {
		return Address{}, NoRunError{}
	}
	return a, nil
}

// Check runs after reloading the home under write.lock.
func (a Address) Check(b bot.Bot) error {
	if a.Bot != b.ID || a.Conversation == "" || a.Attempt < 1 || !b.Trusted() {
		return NoRunError{}
	}
	r, err := Load(filepath.Dir(filepath.Dir(b.Home)), a.Run)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if r.Address() != a || r.Status != "running" || r.Phase != "accepted" || !r.StopAt.IsZero() || r.Reconcile {
		return NoRunError{}
	}
	return nil
}

func (r Run) StartJob() bool { return r.Source == "job" && strings.HasPrefix(r.Prompt, "start\n") }

// Intent repeats admission with the latest queue under write.lock, excluding this reservation.
func (r Run) Intent(g Gate) Decision {
	if r.Status != "running" || r.Phase != "preparing" || !r.StopAt.IsZero() || r.Reconcile || r.Segment != g.Segment || r.Session != "" && r.Session != g.Session {
		return r.do()
	}
	check := r
	check.Status, g.Reserved = "queued", true
	d := check.Admit(g)
	if d.Status == "skipped" || d.Status == "error" {
		d.Phase = "final"
		d.Actions = append([]Action{WriteFinal}, d.Actions...)
		return d
	}
	if slices.Contains(d.Actions, FetchLimits) {
		return r.do(FetchLimits)
	}
	if !slices.Contains(d.Actions, OpenProcess) || d.Agent != r.Agent {
		return r.do()
	}
	r.SendingAt, r.Session, r.Phase, r.ResumeAt = g.Now, g.Session, "intent", time.Time{}
	return r.do(WriteIntent, SaveRecord, Send)
}

// Fact is scoped to the process launched for Address. Completed text is the
// unique main answer selected by the adapter, never a delta.
type Fact struct {
	Address
	Kind                             string
	At, ResetAt                      time.Time
	Session, Turn, InputID, Provider string
	ActualProfile                    agent.Profile
	Text, Reason                     string
	Files                            []string
	ItemWorking                      bool
}

const StopTimeout = 5 * time.Second

func (r Run) AdvanceAttempt(f Fact) Decision {
	if r.Status != "running" || r.Attempt < 1 || r.Address() != f.Address {
		return r.do()
	}
	switch f.Kind {
	case "recover":
		r.Reconcile = true
		return r.do(SaveRecord, CheckHistory)
	case "stop":
		if !r.StopAt.IsZero() {
			return r.do()
		}
		r.StopAt, r.Reason = f.At, f.Reason
		if r.Phase == "intent" {
			return r.do(WriteStop, SaveRecord)
		}
		if r.Phase == "accepted" {
			return r.do(WriteStop, SaveRecord, Interrupt)
		}
		if r.Reason == "timeout" {
			r.Status = "timeout"
		} else {
			r.Status, r.Reason = "canceled", "before_send"
		}
		r.Phase, r.EndedAt = "final", f.At
		return r.do(WriteStop, WriteFinal, SaveRecord)
	case "lost":
		r.Status, r.Reason, r.Reconcile = "error", cmp.Or(f.Reason, "delivery_unknown"), true
	case "rejected":
		if r.Phase != "intent" && r.Phase != "preparing" {
			return r.do()
		}
		r.Status, r.Reason = "error", cmp.Or(f.Reason, "rejected")
	case "accepted":
		if r.Phase != "intent" || r.Session != "" && f.Session != r.Session || !r.AcceptsTurn(f.Session, f.Turn) ||
			(r.InputID != "" && f.InputID != r.InputID) || f.Turn == "" && r.InputID == "" {
			return r.do()
		}
		r.Session, r.Turn, r.ActualProfile, r.Provider = f.Session, f.Turn, f.ActualProfile, f.Provider
		r.Phase, r.Reconcile = "accepted", false
		if r.Continuing() {
			r.Continuations++
		} else {
			r.StartedAt = f.At
		}
		d := r.effects(time.Time{}, WriteAccepted, SaveRecord)
		if !r.StopAt.IsZero() {
			d.Actions = append(d.Actions, Interrupt)
		}
		return d
	default:
		if r.Phase != "accepted" || f.Session != r.Session || r.Turn != "" && f.Turn != r.Turn || r.InputID != "" && f.InputID != r.InputID {
			return r.do()
		}
		r.Reconcile = false
		switch f.Kind {
		case "completed":
			r.Reason = ""
			if f.Text == "" {
				r.Status, r.Reason = "error", "empty_answer"
			} else {
				r.Status, r.Result = "done", Result{Text: f.Text}
				if f.Text != "NO_REPLY" {
					r.Result.Files = slices.Clone(f.Files)
				}
			}
		case "interrupted":
			switch {
			case r.StopAt.IsZero():
				r.Status, r.Reason = "canceled", "interrupted"
			case r.Reason == "timeout":
				r.Status = "timeout"
			default:
				r.Status, r.Reason = "canceled", f.Reason
			}
		case "failed":
			r.Status, r.Reason = "error", f.Reason
		case "limit":
			r.Status, r.Reason = "error", "Usage limit reached."
			switch {
			case !r.CanContinue() || r.Turn == "" || r.Session == "":
			case f.ResetAt.IsZero():
				r.Reason = "Usage limit reached. The reset time is unknown."
			case r.Continuations >= 5:
				r.Reason = "Usage limit reached after five continuations."
			default:
				r.Interruption = Interruption{Session: r.Session, Turn: r.Turn, At: f.At, ResetAt: f.ResetAt}
				r.Status, r.Reason, r.ResumeAt, r.WaitItem = "waiting_limit", "", f.ResetAt, f.ItemWorking
			}
		default:
			return r.do()
		}
	}
	r.Phase = "final"
	if r.Status != "waiting_limit" {
		r.EndedAt = f.At
	}
	return r.effects(time.Time{}, WriteFinal, SaveRecord)
}
