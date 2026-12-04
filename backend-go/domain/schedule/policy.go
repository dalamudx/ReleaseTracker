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

// UntilWindow returns zero only when both the local weekday and wall clock permit a write.
func UntilWindow(now time.Time, loc *time.Location, w *Window) time.Duration {
	const fallback = 5 * time.Minute
	if w == nil || loc == nil {
		return fallback
	}
	start, ok := minuteOfDay(w.Start)
	end, okEnd := minuteOfDay(w.End)
	if !ok || !okEnd {
		return fallback
	}
	// Within each zone-offset interval, wall time advances exactly as fast as UTC.
	// At a transition, evaluate the new local clock rather than inventing a missing hour.
	for cursor := now.In(loc); cursor.Sub(now) <= 9*24*time.Hour; {
		clock := time.Duration(cursor.Hour())*time.Hour + time.Duration(cursor.Minute())*time.Minute + time.Duration(cursor.Second())*time.Second + time.Duration(cursor.Nanosecond())
		_, transition := cursor.ZoneBounds()
		next := 24*time.Hour - clock
		if len(w.Days) == 0 || slices.Contains(w.Days, (int(cursor.Weekday())+6)%7) {
			if start <= end && start <= clock && clock <= end || start > end && (clock >= start || clock <= end) {
				delay := cursor.Sub(now)
				return (delay + time.Second - 1) / time.Second * time.Second
			}
			if start > clock {
				next = start - clock
			}
		}
		if transition.After(cursor) && transition.Sub(cursor) < next {
			next = transition.Sub(cursor)
		}
		cursor = cursor.Add(next)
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
