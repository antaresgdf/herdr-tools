package schedule

import (
	"strings"
	"testing"
	"time"
)

func instant(t *testing.T, value string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func TestNext(t *testing.T) {
	for _, tc := range []struct {
		name, spec, after, want string
	}{
		{"hourly", "hourly", "2026-01-31T23:00:00Z", "2026-02-01T00:00:00Z"},
		{"daily", "daily@09:05", "2026-06-01T09:04:59Z", "2026-06-01T09:05:00Z"},
		{"weekend", "weekdays@09:00", "2026-06-05T09:00:00Z", "2026-06-08T09:00:00Z"},
		{"weekly", "weekly@3@17:20", "2026-06-01T00:00:00Z", "2026-06-03T17:20:00Z"},
		{"sunday", "weekly@0@08:00", "2026-06-01T00:00:00Z", "2026-06-07T08:00:00Z"},
		{"lists", "5,35 6,19 * 1,6 *", "2026-06-01T06:36:00Z", "2026-06-01T19:05:00Z"},
		{"range step", "5-40/15 8-17 * * 1-5", "2026-06-01T08:20:00Z", "2026-06-01T08:35:00Z"},
		{"step from start", "5/20 * * * *", "2026-06-01T08:05:00Z", "2026-06-01T08:25:00Z"},
		{"wildcard step", "*/20 */3 * * *", "2026-06-01T09:40:01Z", "2026-06-01T12:00:00Z"},
		{"short month", "0 9 31 * *", "2026-01-31T09:00:00Z", "2026-03-31T09:00:00Z"},
		{"leap day", "0 0 29 2 *", "2096-02-29T00:00:00Z", "2104-02-29T00:00:00Z"},
		{"month day matches", "0 0 13 * 1", "2026-06-12T23:59:00Z", "2026-06-13T00:00:00Z"},
		{"weekday matches", "0 0 31 2 1", "2026-01-01T00:00:00Z", "2026-02-02T00:00:00Z"},
		{"sunday range", "0 0 * * 6-7", "2026-06-06T00:00:00Z", "2026-06-07T00:00:00Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Parse(tc.spec, time.UTC)
			if err != nil {
				t.Fatal(err)
			}
			got := s.Next(instant(t, tc.after))
			if !got.Equal(instant(t, tc.want)) {
				t.Fatalf("Next = %v, want %s", got, tc.want)
			}
		})
	}
}

func TestLatest(t *testing.T) {
	for _, tc := range []struct {
		name, spec, since, now, want string
	}{
		{"after sleep", "*/15 * * * *", "2026-06-01T21:30:05Z", "2026-06-02T07:42:00Z", "2026-06-02T07:30:00Z"},
		{"older than 12h", "daily@03:00", "2026-06-01T00:00:00Z", "2026-06-04T22:00:00Z", "2026-06-04T03:00:00Z"},
		{"both bounds", "hourly", "2026-06-01T09:00:00Z", "2026-06-01T09:00:00Z", "2026-06-01T09:00:00Z"},
		{"before enabled", "hourly", "2026-06-01T09:00:01Z", "2026-06-01T09:59:59Z", ""},
		{"short month", "0 0 31 * *", "2026-01-01T00:00:00Z", "2026-03-01T00:00:00Z", "2026-01-31T00:00:00Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Parse(tc.spec, time.UTC)
			if err != nil {
				t.Fatal(err)
			}
			got, ok := s.Latest(instant(t, tc.since), instant(t, tc.now))
			if ok != (tc.want != "") || ok && !got.Equal(instant(t, tc.want)) {
				t.Fatalf("Latest = %v, %v, want %q", got, ok, tc.want)
			}
		})
	}
}

func TestClockChanges(t *testing.T) {
	for _, tc := range []struct {
		name, zone, spec, before, slot, now, next string
	}{
		{"spring", "Europe/Berlin", "daily@02:30",
			"2026-03-29T00:59:59Z", "2026-03-29T03:00:00+02:00", "2026-03-29T01:10:00Z", "2026-03-30T02:30:00+02:00"},
		{"spring west of UTC", "America/New_York", "daily@02:30",
			"2026-03-08T06:59:59Z", "2026-03-08T03:00:00-04:00", "2026-03-08T07:01:00Z", "2026-03-09T02:30:00-04:00"},
		{"coincident minutes", "America/New_York", "0,15,45 2,3 * * *",
			"2026-03-08T06:59:59Z", "2026-03-08T03:00:00-04:00", "2026-03-08T07:00:00Z", "2026-03-08T03:15:00-04:00"},
		{"half hour gap", "Australia/Lord_Howe", "daily@02:10",
			"2026-10-04T01:59:59+10:30", "2026-10-04T02:30:00+11:00", "2026-10-04T02:31:00+11:00", "2026-10-05T02:10:00+11:00"},
		{"autumn", "Europe/Berlin", "daily@02:30",
			"2026-10-25T00:10:00Z", "2026-10-25T02:30:00+02:00", "2026-10-25T02:10:00+01:00", "2026-10-26T02:30:00+01:00"},
		{"repeated hour", "America/New_York", "*/15 * * * *",
			"2026-11-01T01:30:00-04:00", "2026-11-01T01:45:00-04:00", "2026-11-01T01:45:00-05:00", "2026-11-01T02:00:00-05:00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loc, err := time.LoadLocation(tc.zone)
			if err != nil {
				t.Fatal(err)
			}
			s, err := Parse(tc.spec, loc)
			if err != nil {
				t.Fatal(err)
			}
			before, slot, now := instant(t, tc.before), instant(t, tc.slot), instant(t, tc.now)
			if got := s.Next(before); !got.Equal(slot) || got.Location() != loc {
				t.Errorf("Next = %v, want %v in %s", got, slot, loc)
			}
			if got := s.Next(slot); !got.Equal(instant(t, tc.next)) {
				t.Errorf("Next after slot = %v, want %s", got, tc.next)
			}
			if got, ok := s.Latest(before, now); !ok || !got.Equal(slot) || got.Location() != loc {
				t.Errorf("Latest = %v, %v, want %v in %s", got, ok, slot, loc)
			}
			if got, ok := s.Latest(slot.Add(time.Second), now); ok {
				t.Errorf("duplicate slot %v", got)
			}
		})
	}
}

func TestInvalidSchedule(t *testing.T) {
	for _, tc := range []struct{ spec, field string }{
		{"0 0 * *", "fields"},
		{"0 0 * * * *", "fields"},
		{"60 * * * *", "minute"},
		{"* 24 * * *", "hour"},
		{"* * 0 * *", "day of month"},
		{"* * * 13 *", "month"},
		{"* * * * 8", "day of week"},
		{"*/0 * * * *", "minute"},
		{"*/61 * * * *", "minute"},
		{"1-10/ * * * *", "minute"},
		{"*/2/3 * * * *", "minute"},
		{"* 12-7 * * *", "hour"},
		{"* 7, * * *", "hour"},
		{"* * * -1 *", "month"},
		{"* * * * +1", "day of week"},
		{"0 0 31 2 *", "day of month"},
		{"0 0 31 4,6,9,11 *", "day of month"},
		{"daily@24:00", "hour"},
		{"weekdays@09:60", "minute"},
		{"daily@9:00", "hour"},
		{"daily@09:0", "minute"},
		{"daily@09", "time"},
		{"weekly@8@09:00", "day of week"},
		{"weekly@1-5@09:00", "day of week"},
		{"monthly@09:00", "preset"},
	} {
		t.Run(tc.spec, func(t *testing.T) {
			if _, err := Parse(tc.spec, time.UTC); err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Errorf("Parse(%q) error = %v, want %q", tc.spec, err, tc.field)
			}
		})
	}
}
