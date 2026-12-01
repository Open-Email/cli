package coreapi

import (
	"testing"
	"time"
)

// An all-day invitation's start is midnight UTC of its DATE, to be shown as
// that date (core's `allDay`). Shown as an instant in the reader's zone, it
// lands on the day before anywhere west of UTC. An event's DTEND is exclusive,
// so its last day is the one before it; a to-do's DUE is the deadline itself.
func TestMessageInvitationAllDayDates(t *testing.T) {
	day := func(d int) *int64 {
		sec := time.Date(2026, time.November, d, 0, 0, 0, 0, time.UTC).Unix()
		return &sec
	}
	todo := "VTODO"
	event := "VEVENT"
	timed := time.Date(2026, time.November, 26, 9, 30, 0, 0, time.UTC).Unix()
	cases := []struct {
		name string
		inv  MessageInvitation
		want string
		ok   bool
	}{
		{"a timed event is not all-day", MessageInvitation{DTStart: &timed, DTEnd: day(27)}, "", false},
		{"all-day with no start", MessageInvitation{AllDay: true, DTEnd: day(27)}, "", false},
		{"one day: its end is the next midnight", MessageInvitation{AllDay: true, Component: &event, DTStart: day(26), DTEnd: day(27)}, "2026-11-26", true},
		{"one day, no component named", MessageInvitation{AllDay: true, DTStart: day(26), DTEnd: day(27)}, "2026-11-26", true},
		{"one day with no end", MessageInvitation{AllDay: true, DTStart: day(26)}, "2026-11-26", true},
		{"three days end on the third", MessageInvitation{AllDay: true, Component: &event, DTStart: day(26), DTEnd: day(29)}, "2026-11-26 → 2026-11-28", true},
		{"an end before the start names no second date", MessageInvitation{AllDay: true, DTStart: day(26), DTEnd: day(25)}, "2026-11-26", true},
		{"a to-do is due on its DUE date", MessageInvitation{AllDay: true, Component: &todo, DTStart: day(26), DTEnd: day(28)}, "2026-11-26 → 2026-11-28", true},
		{"a to-do due the day it starts", MessageInvitation{AllDay: true, Component: &todo, DTStart: day(26), DTEnd: day(26)}, "2026-11-26", true},
	}
	for _, tc := range cases {
		got, ok := tc.inv.AllDayDates()
		if got != tc.want || ok != tc.ok {
			t.Errorf("%s: AllDayDates() = (%q, %v), want (%q, %v)", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}
