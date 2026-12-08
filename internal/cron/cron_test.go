package cron

import (
	"strings"
	"testing"
	"time"
)

func TestParseAndMatch(t *testing.T) {
	for _, tc := range []struct {
		expr, at string
		want     bool
	}{
		{" 0,10-20/5\t*/6 1-3 1,12 * ", "2026-12-02T06:15:00Z", true},
		{"0,10-20/5 */6 1-3 1,12 *", "2026-01-01T00:00:00Z", true},
		{"0,10-20/5 */6 1-3 1,12 *", "2026-12-02T06:14:00Z", false},
		{"0,10-20/5 */6 1-3 1,12 *", "2026-12-02T07:15:00Z", false},
		{"0,10-20/5 */6 1-3 1,12 *", "2026-12-04T06:15:00Z", false},
		{"0,10-20/5 */6 1-3 1,12 *", "2026-11-02T06:15:00Z", false},
		{"0 0 * * 0", "2026-12-06T00:00:00Z", true},
		{"0 0 * * 7", "2026-12-06T00:00:00Z", true},
		{"0 0 * * 5-7/2", "2026-12-06T00:00:00Z", true},
		{"0 0 * * 0,7", "2026-12-07T00:00:00Z", false},
		{"0 6 1 * 1", "2026-12-01T06:00:00Z", true},
		{"0 6 1 * 1", "2026-12-07T06:00:00Z", true},
		{"0 6 1 * 1", "2026-12-08T06:00:00Z", false},
		{"0 6 * * 1", "2026-12-01T06:00:00Z", false},
		{"0 6 1 * *", "2026-12-07T06:00:00Z", false},
		{"0 6 */2 * 1", "2026-12-07T06:00:00Z", true},
		{"0 6 */2,2 * 1", "2026-12-01T06:00:00Z", false},
		{"0 6 2,*/2 * 1", "2026-12-01T06:00:00Z", true},
		{"1-59/9007199254740991 * * * *", "2026-12-02T06:01:00Z", true},
		{"1-59/9007199254740991 * * * *", "2026-12-02T06:02:00Z", false},
	} {
		s, err := Parse(tc.expr)
		if err != nil {
			t.Fatal(err)
		}
		parts := ZonedParts(instant(t, tc.at), time.UTC)
		if got := s.Matches(parts); got != tc.want {
			t.Errorf("%q at %s = %v, want %v", tc.expr, tc.at, got, tc.want)
		}
	}
}

func TestFieldErrors(t *testing.T) {
	for _, tc := range []struct{ expr, want string }{
		{"", "5 cron fields"}, {"0 0 * *", "5 cron fields"}, {"0 0 0 * * *", "5 cron fields"},
		{"60 * * * *", "minute: values must be between 0 and 59"},
		{"* 24 * * *", "hour: values must be between 0 and 23"},
		{"* * 0 * *", "dayOfMonth: values must be between 1 and 31"},
		{"* * * 13 *", "month: values must be between 1 and 12"},
		{"* * * * 8", "dayOfWeek: values must be between 0 and 7"},
		{"9-2 * * * *", "minute: range start exceeds end"},
		{"*/0 * * * *", "minute: step must be a positive integer"},
		{"*/9007199254740992 * * * *", "minute: step must be a positive integer"},
		{"*/-2 * * * *", "minute: invalid"}, {"1.5 * * * *", "minute: invalid"},
		{"*/1.5 * * * *", "minute: invalid"}, {"5/2 * * * *", "minute: a step requires a range"},
		{"5,,6 * * * *", "minute: invalid"}, {"*-6 * * * *", "minute: invalid"},
		{"* * * * Mon", "dayOfWeek: invalid"},
	} {
		if _, err := Parse(tc.expr); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Parse(%q): %v, want %q", tc.expr, err, tc.want)
		}
	}
}

func TestZonedParts(t *testing.T) {
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	got := ZonedParts(instant(t, "2026-01-04T16:05:34Z"), shanghai)
	want := DateParts{Year: 2026, Month: 1, Day: 5, Hour: 0, Minute: 5, DayOfWeek: 1, MinuteKey: "2026-01-05 00:05"}
	if got != want {
		t.Errorf("ZonedParts = %+v, want %+v", got, want)
	}
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	if got := ZonedParts(instant(t, "2026-03-08T06:59:59Z"), newYork).MinuteKey; got != "2026-03-08 01:59" {
		t.Errorf("before DST change: %s", got)
	}
	if got := ZonedParts(instant(t, "2026-03-08T07:00:00Z"), newYork).MinuteKey; got != "2026-03-08 03:00" {
		t.Errorf("after DST change: %s", got)
	}
}

func instant(t *testing.T, text string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, text)
	if err != nil {
		t.Fatal(err)
	}
	return at
}
