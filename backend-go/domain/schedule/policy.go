// Package schedule implements the time rules of the 1.1.19 durable worker.
package schedule

import (
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Policy struct {
	Poll      time.Duration
	Mutations int
	Zone      *time.Location
}

func Settings(poll, mutations, zone string) Policy {
	number := func(s string, fallback, hi int) int {
		s = strings.TrimSpace(s)
		if s == "" || strings.Trim(s, "0123456789") != "" {
			return fallback
		}
		v, e := strconv.Atoi(s)
		if e != nil || v < 1 || v > hi {
			return fallback
		}
		return v
	}
	zone = strings.TrimSpace(zone)
	loc, e := time.LoadLocation(zone)
	if e != nil || zone == "Local" {
		loc = time.UTC
	}
	return Policy{time.Duration(number(poll, 2, 60)) * time.Second, number(mutations, 1, 3), loc}
}

type Window struct {
	Start, End string
	Days       []int
}

func minuteOfDay(s string) (time.Duration, bool) {
	h, m, ok := strings.Cut(s, ":")
	if !ok {
		return 0, false
	}
	a, e := strconv.Atoi(strings.TrimSpace(h))
	b, f := strconv.Atoi(strings.TrimSpace(m))
	return time.Duration(60*a+b) * time.Minute, e == nil && f == nil && a >= 0 && a < 24 && b >= 0 && b < 60
}

// Match zoneinfo fold=0: first occurrence of an overlap, pre-transition offset in a gap.
func opening(wall time.Time, loc *time.Location) time.Time {
	_, prev := wall.Add(-36 * time.Hour).In(loc).Zone()
	_, next := wall.Add(36 * time.Hour).In(loc).Zone()
	first := wall.Add(-time.Duration(prev) * time.Second)
	_, actual := first.In(loc).Zone()
	if actual == prev || prev == next {
		return first
	}
	second := wall.Add(-time.Duration(next) * time.Second)
	_, actual = second.In(loc).Zone()
	if actual == next {
		return second
	}
	return first
}

// The released overnight predicate tests the current local weekday, not yesterday's weekday.
func UntilWindow(now time.Time, loc *time.Location, w *Window) time.Duration {
	const fallback = 5 * time.Minute
	if w == nil {
		return fallback
	}
	start, ok := minuteOfDay(w.Start)
	end, okEnd := minuteOfDay(w.End)
	if !ok || !okEnd {
		return fallback
	}
	now = now.In(loc)
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	tod := time.Duration(now.Hour())*time.Hour + time.Duration(now.Minute())*time.Minute + time.Duration(now.Second())*time.Second + time.Duration(now.Nanosecond()/1000)*time.Microsecond
	allowed := func(d time.Time) bool { return len(w.Days) == 0 || slices.Contains(w.Days, (int(d.Weekday())+6)%7) }
	if allowed(day) && (start <= end && start <= tod && tod <= end || start > end && (tod >= start || tod <= end)) {
		return 0
	}
	for i := 0; i <= 7; i++ {
		d := day.AddDate(0, 0, i)
		if !allowed(d) || i == 0 && start <= tod {
			continue
		}
		delay := opening(d.Add(start), loc).Sub(now)
		return time.Duration(math.Ceil(delay.Seconds())) * time.Second
	}
	return fallback
}

// RetryAfter accepts delta seconds or an HTTP date. Ignore values that cannot be represented safely.
func RetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if n, e := strconv.ParseFloat(value, 64); e == nil {
		if !(n > 0) || math.IsInf(n, 0) {
			return 0
		}
		if n >= float64(math.MaxInt64)/1e9 {
			return time.Duration(math.MaxInt64)
		}
		return time.Duration(n * 1e9)
	}
	if date, e := http.ParseTime(value); e == nil && date.After(now) {
		return date.Sub(now)
	}
	return 0
}
func RetryDelay(attempt int, retryAfter time.Duration, jitter float64) time.Duration {
	base := [3]time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute}[max(0, min(attempt-1, 2))]
	return max(retryAfter, base+time.Duration(float64(base)*0.1*jitter))
}
