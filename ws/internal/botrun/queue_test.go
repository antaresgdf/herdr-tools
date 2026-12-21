package botrun

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestHeldQueue(t *testing.T) {
	at := func(n int) time.Time { return now.Add(time.Duration(n) * time.Minute) }
	ask := func(id, via string, minute int) Run {
		return Request{Bot: "b", Conversation: "c", MessageID: id, Via: via, Text: id, Profile: codex, Now: at(minute)}.Queue().Run
	}
	waiting, telegram, window := ask("waiting", "panel", 0), ask("telegram", "telegram", 2), ask("window", "panel", 3)
	fresh := ask("fresh", "terminal", 0)
	fresh.Fresh = true
	for _, tc := range []struct {
		name    string
		r       Run
		history []Run
		want    string
	}{
		{"queued before", waiting, []Run{waiting}, "queued"},
		{"behind the held one", telegram, []Run{waiting, telegram}, "queued"},
		{"nothing held", telegram, []Run{telegram}, "running"},
		{"new window message", window, []Run{waiting, telegram, window}, "running"},
		{"new session", fresh, []Run{waiting, fresh}, "running"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := gate(Request{Profile: codex})
			g.PausedAt, g.History = at(1), tc.history
			if d := tc.r.Admit(g); d.Status != tc.want {
				t.Fatal(d.Status, d.Actions)
			}
		})
	}
}

func TestMoveQueued(t *testing.T) {
	root := t.TempDir()
	b := home(t, root, "demo")
	send := func(id string, at time.Time) {
		_, _, err := Enqueue(t.Context(), b, Request{Bot: b.ID, Conversation: "c", MessageID: id, Via: "panel", Text: id, Profile: codex, Now: at}.Queue().Run)
		check(t, err)
	}
	// Messages of one moment still have distinct places after a move.
	for i, id := range []string{"a", "b", "c", "d"} {
		send(id, now.Add(time.Duration(i/2)*time.Second))
	}
	order := func() []string {
		runs, err := List(root)
		check(t, err)
		slices.SortFunc(runs, func(a, b Run) int {
			if a.before(b) {
				return -1
			}
			return 1
		})
		var ids []string
		for _, r := range runs {
			ids = append(ids, r.MessageID)
		}
		return ids
	}
	first := order()
	move := func(id, before string, want ...string) {
		t.Helper()
		check(t, MoveQueued(t.Context(), b, "c", id, before))
		if got := order(); !slices.Equal(got, want) {
			t.Fatal(got, want)
		}
	}
	a, c2, c3, d := first[0], first[1], first[2], first[3]
	move(d, a, d, a, c2, c3)
	move(d, d, d, a, c2, c3)
	move(a, "", d, c2, c3, a)
	move(c3, c2, d, c3, c2, a)
	send("new", now.Add(time.Minute))
	if got := order(); got[4] != "new" {
		t.Fatal(got)
	}
	for _, args := range [][2]string{{"absent", ""}, {a, "absent"}} {
		if err := MoveQueued(t.Context(), b, "c", args[0], args[1]); !errors.Is(err, ErrTaken) {
			t.Error(args, err)
		}
	}
}
