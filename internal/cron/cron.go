package cron

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const minuteLayout = "2006-01-02 15:04"

type DateParts struct {
	Year, Month, Day, Hour, Minute, DayOfWeek int
	MinuteKey                                 string
}

func ZonedParts(t time.Time, loc *time.Location) DateParts {
	local := t.In(loc)
	return DateParts{
		Year: local.Year(), Month: int(local.Month()), Day: local.Day(),
		Hour: local.Hour(), Minute: local.Minute(), DayOfWeek: int(local.Weekday()),
		MinuteKey: local.Format(minuteLayout),
	}
}

type field struct {
	values   [60]bool
	wildcard bool
}

type Schedule struct {
	minute, hour, dayOfMonth, month, dayOfWeek field
}

func Parse(expr string) (*Schedule, error) {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return nil, fmt.Errorf("expected 5 cron fields, got %d", len(fields))
	}
	s := Schedule{}
	for i, spec := range []struct {
		name     string
		min, max int
		dest     *field
	}{
		{"minute", 0, 59, &s.minute},
		{"hour", 0, 23, &s.hour},
		{"dayOfMonth", 1, 31, &s.dayOfMonth},
		{"month", 1, 12, &s.month},
		{"dayOfWeek", 0, 7, &s.dayOfWeek},
	} {
		if err := spec.dest.parse(fields[i], spec.min, spec.max, i == 4); err != nil {
			return nil, fmt.Errorf("%s: %w", spec.name, err)
		}
	}
	return &s, nil
}

var itemPattern = regexp.MustCompile(`^(\*|[0-9]+)(?:-([0-9]+))?(?:/([0-9]+))?$`)

func (f *field) parse(expr string, lower, upper int, weekday bool) error {
	f.wildcard = strings.HasPrefix(expr, "*")
	for _, item := range strings.Split(expr, ",") {
		match := itemPattern.FindStringSubmatch(item)
		if match == nil || (match[1] == "*" && match[2] != "") {
			return fmt.Errorf("invalid cron item %q; use integers, ranges, or wildcards", item)
		}
		first, last, stepText := match[1], match[2], match[3]
		start, end, step := lower, upper, 1
		if first != "*" {
			if last == "" {
				last = first
			}
			var firstErr, lastErr error
			start, firstErr = strconv.Atoi(first)
			end, lastErr = strconv.Atoi(last)
			if firstErr != nil || lastErr != nil || start < lower || start > upper || end < lower || end > upper {
				return fmt.Errorf("values must be between %d and %d in %q", lower, upper, item)
			}
			if start > end {
				return fmt.Errorf("range start exceeds end in %q", item)
			}
		}
		if stepText != "" {
			if first != "*" && match[2] == "" {
				return fmt.Errorf("a step requires a range or wildcard in %q", item)
			}
			n, err := strconv.ParseUint(stepText, 10, 53)
			if err != nil || n == 0 {
				return fmt.Errorf("step must be a positive integer in %q", item)
			}
			// Larger steps still match the first value of this range.
			step = int(min(n, uint64(upper-lower+1)))
		}
		for value := start; value <= end; value += step {
			matchValue := value
			if weekday && value == 7 {
				matchValue = 0
			}
			f.values[matchValue] = true
		}
	}
	return nil
}

func (f field) contains(value int) bool {
	return value >= 0 && value < len(f.values) && f.values[value]
}

func (s *Schedule) Matches(parts DateParts) bool {
	if !s.minute.contains(parts.Minute) || !s.hour.contains(parts.Hour) || !s.month.contains(parts.Month) {
		return false
	}
	day := s.dayOfMonth.contains(parts.Day)
	weekday := s.dayOfWeek.contains(parts.DayOfWeek)
	if s.dayOfMonth.wildcard || s.dayOfWeek.wildcard {
		return day && weekday
	}
	return day || weekday
}
