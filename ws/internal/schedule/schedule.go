// Package schedule computes local run times for bot automations.
package schedule

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

type field [60]bool

// Schedule is a recurring set of local minutes in one time zone.
type Schedule struct {
	loc                 *time.Location
	day, month, weekday field
	eitherDay           bool
	minutes             []int // sorted minutes since local midnight
}

// Parse accepts a five-field cron expression or an hourly, daily, weekdays
// or weekly preset. Sunday is 0 or 7.
func Parse(spec string, loc *time.Location) (*Schedule, error) {
	parts := strings.Fields(spec)
	if len(parts) == 1 {
		var err error
		parts, err = preset(parts[0])
		if err != nil {
			return nil, err
		}
	}
	if len(parts) != 5 {
		return nil, fmt.Errorf("expected 5 cron fields, got %d", len(parts))
	}
	s := &Schedule{loc: loc, eitherDay: parts[2] != "*" && parts[4] != "*"}
	var minute, hour field
	for i, f := range []struct {
		name     string
		min, max int
		set      *field
	}{
		{"minute", 0, 59, &minute},
		{"hour", 0, 23, &hour},
		{"day of month", 1, 31, &s.day},
		{"month", 1, 12, &s.month},
		{"day of week", 0, 7, &s.weekday},
	} {
		if !f.set.parse(parts[i], f.min, f.max) {
			return nil, fmt.Errorf("invalid %s %q (range %d-%d)", f.name, parts[i], f.min, f.max)
		}
	}
	s.weekday[0] = s.weekday[0] || s.weekday[7]
	for h := range 24 {
		for m := range 60 {
			if hour[h] && minute[m] {
				s.minutes = append(s.minutes, h*60+m)
			}
		}
	}
	// A leap year contains every possible month/day and every weekday in each month.
	for d := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC); d.Year() == 2000; d = d.AddDate(0, 0, 1) {
		if s.matches(d) {
			return s, nil
		}
	}
	return nil, fmt.Errorf("day of month %q never occurs in month %q", parts[2], parts[3])
}

func preset(spec string) ([]string, error) {
	if spec == "hourly" {
		return []string{"0", "*", "*", "*", "*"}, nil
	}
	name, clock, _ := strings.Cut(spec, "@")
	weekday := "*"
	switch name {
	case "daily":
	case "weekdays":
		weekday = "1-5"
	case "weekly":
		weekday, clock, _ = strings.Cut(clock, "@")
		if len(weekday) != 1 || number(weekday) < 0 {
			return nil, fmt.Errorf("invalid day of week %q (range 0-7)", weekday)
		}
	default:
		return nil, fmt.Errorf("unknown schedule preset %q", name)
	}
	h, m, ok := strings.Cut(clock, ":")
	if !ok {
		return nil, fmt.Errorf("invalid time %q (expected HH:MM)", clock)
	}
	if len(h) != 2 || number(h) < 0 {
		return nil, fmt.Errorf("invalid hour %q (expected HH)", h)
	}
	if len(m) != 2 || number(m) < 0 {
		return nil, fmt.Errorf("invalid minute %q (expected MM)", m)
	}
	return []string{m, h, "*", "*", weekday}, nil
}

func number(text string) int {
	n, err := strconv.ParseUint(text, 10, 8)
	if err != nil {
		return -1
	}
	return int(n)
}

func (f *field) parse(text string, min, max int) bool {
	for part := range strings.SplitSeq(text, ",") {
		base, by, stepped := strings.Cut(part, "/")
		step := 1
		if stepped {
			step = number(by)
			if step < 1 || step > max-min+1 {
				return false
			}
		}
		lo, hi := min, max
		if base != "*" {
			a, b, span := strings.Cut(base, "-")
			lo = number(a)
			if span {
				hi = number(b)
			} else if !stepped {
				hi = lo
			}
		}
		if lo < min || hi > max || lo > hi {
			return false
		}
		for n := lo; n <= hi; n += step {
			f[n] = true
		}
	}
	return true
}

func (s *Schedule) matches(date time.Time) bool {
	if !s.month[date.Month()] {
		return false
	}
	day, weekday := s.day[date.Day()], s.weekday[date.Weekday()]
	if s.eitherDay {
		return day || weekday
	}
	return day && weekday
}

// Next returns the first slot strictly later than the given instant.
func (s *Schedule) Next(after time.Time) time.Time {
	return s.find(after, 1)
}

// Latest returns the last slot in [since, now], if any.
func (s *Schedule) Latest(since, now time.Time) (time.Time, bool) {
	slot := s.find(now, -1)
	if slot.Before(since) {
		return time.Time{}, false
	}
	return slot, true
}

func (s *Schedule) find(bound time.Time, direction int) time.Time {
	y, m, d := bound.In(s.loc).Date()
	// Walk calendar dates in UTC so a clock change cannot skip a date.
	date := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	for ; ; date = date.AddDate(0, 0, direction) {
		if !s.matches(date) {
			continue
		}
		i := sort.Search(len(s.minutes), func(i int) bool {
			return s.slot(date, s.minutes[i]).After(bound)
		})
		if direction < 0 {
			i--
		}
		if i >= 0 && i < len(s.minutes) {
			return s.slot(date, s.minutes[i])
		}
	}
}

func (s *Schedule) slot(date time.Time, minute int) time.Time {
	y, m, d := date.Date()
	t := time.Date(y, m, d, 0, minute, 0, 0, s.loc)
	start, end := t.ZoneBounds()
	_, offset := t.Zone()

	// time.Date may put a missing minute on either side of the gap.
	want := date.Add(time.Duration(minute) * time.Minute)
	got := t.UTC().Add(time.Duration(offset) * time.Second)
	switch got.Compare(want) {
	case -1:
		return end
	case 1:
		return start
	}

	// During a repeat, prefer the first occurrence under the old offset.
	if !start.IsZero() {
		_, previous := start.Add(-time.Second).Zone()
		first := t.Add(time.Duration(offset-previous) * time.Second)
		if first.Before(start) {
			return first
		}
	}
	return t
}
