package schedule

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestWindowAndSettings(t *testing.T) {
	p := Settings(" 06 ", "2", " America/New_York ")
	if p.Poll != 6*time.Second || p.Mutations != 2 || p.Zone.String() != "America/New_York" {
		t.Fatal(p)
	}
	for _, z := range []string{"", "Local", "not/a/zone"} {
		p := Settings("+2", "4", z)
		if p.Poll != 2*time.Second || p.Mutations != 1 || p.Zone != time.UTC {
			t.Fatal(p)
		}
	}
	ny := p.Zone
	cases := []struct {
		now  string
		w    *Window
		want time.Duration
	}{
		{"2025-01-06T04:59:59.500000Z", &Window{"00:00", "00:01", []int{0}}, time.Second},
		{"2025-01-06T06:00:00Z", &Window{"23:00", "02:00", []int{0}}, 0},
		{"2025-01-07T06:00:00Z", &Window{"23:00", "02:00", []int{0}}, 143 * time.Hour},
		{"2025-03-09T06:00:00Z", &Window{"02:30", "02:31", nil}, 24*time.Hour + 30*time.Minute},
		{"2025-03-09T06:59:59Z", &Window{"02:30", "03:30", nil}, time.Second},
		{"2025-11-02T05:59:59Z", &Window{"01:00", "01:10", nil}, time.Second},
		{"2025-11-02T06:10:00Z", &Window{"01:30", "01:31", nil}, 20 * time.Minute},
		{"2025-11-02T04:30:00Z", &Window{"01:30", "01:31", nil}, time.Hour},
		{"2025-11-02T04:30:00Z", nil, 5 * time.Minute}, {"2025-11-02T04:30:00Z", &Window{"24:00", "00:00", nil}, 5 * time.Minute},
	}
	for _, c := range cases {
		now, e := time.Parse(time.RFC3339Nano, c.now)
		if e != nil {
			t.Fatal(e)
		}
		if got := UntilWindow(now, ny, c.w); got != c.want {
			t.Errorf("%s: got %v want %v", c.now, got, c.want)
		}
	}
}

func TestSelectedWeekdayInShanghai(t *testing.T) {
	zone := Settings("", "", "Asia/Shanghai").Zone
	window := &Window{"23:00", "02:00", []int{0}}
	for stamp, allowed := range map[string]bool{
		"2025-01-05T16:00:00Z": true, // Monday midnight
		"2025-01-05T18:00:00Z": true, // Monday 02:00
		"2025-01-05T18:00:01Z": false,
		"2025-01-06T15:00:00Z": true,  // Monday 23:00
		"2025-01-06T16:00:00Z": false, // Tuesday midnight
		"2025-01-06T17:00:00Z": false,
	} {
		now, err := time.Parse(time.RFC3339, stamp)
		if err != nil {
			t.Fatal(err)
		}
		delay := UntilWindow(now, zone, window)
		if (delay == 0) != allowed || UntilWindow(now.Add(delay), zone, window) != 0 {
			t.Errorf("%s: unexpected next window in %v", stamp, delay)
		}
	}
}
func TestReleasedWindowPredicate(t *testing.T) {
	raw, e := os.ReadFile("../../../compat/schedule/release.json")
	if e != nil {
		t.Fatal(e)
	}
	var cases []struct {
		Case, Now, Start, End string
		Days                  []int
		Seconds               int
		WriteGate             bool `json:"write_gate"`
	}
	if e = json.Unmarshal(raw, &cases); e != nil || len(cases) != 5 {
		t.Fatal(e)
	}
	zone := Settings("", "", "America/New_York").Zone
	for _, c := range cases {
		now, e := time.Parse(time.RFC3339, c.Now)
		if e != nil {
			t.Fatal(e)
		}
		v := UntilWindow(now, zone, &Window{Start: c.Start, End: c.End, Days: c.Days})
		if v < 0 || (v == 0) != c.WriteGate {
			t.Errorf("%s: %s; original gate=%v delay=%ds", c.Case, v, c.WriteGate, c.Seconds)
		}
	}
}
func TestRetry(t *testing.T) {
	now := time.Unix(0, 0)
	for s, want := range map[string]time.Duration{"1.5": 1500 * time.Millisecond, "Thu, 01 Jan 1970 00:01:00 GMT": time.Minute, "invalid": 0, "-3": 0, "NaN": 0} {
		if got := RetryAfter(s, now); got != want {
			t.Fatalf("%s got %v", s, got)
		}
	}
	if RetryDelay(1, 0, 1) != 33*time.Second || RetryDelay(2, 0, 0) != 120*time.Second || RetryDelay(4, 11*time.Minute, 0) != 11*time.Minute {
		t.Fatal("backoff drift")
	}
}
