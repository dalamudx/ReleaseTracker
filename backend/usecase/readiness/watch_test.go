package readiness

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestWatchDue(t *testing.T) {
	s := WatchState{RunID: 1, Checked: 2000}
	if s.Due(1, 2299, 300) || !s.Due(1, 2300, 300) || !s.Due(2, 2100, 300) || s.Due(1, 4000, 0) || s.Due(2, 4000, 299) || s.Due(1, 100000, 86401) {
		t.Fatal("inspection interval or run reset")
	}
}

func TestReleasedWatchEpisodes(t *testing.T) {
	path := os.Getenv("RT_WATCH_CASES")
	if path == "" {
		t.Skip("requires runtime-health-watch oracle")
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	var cases []struct {
		Run            int64
		Now            float64
		Prior, Want    WatchState
		Sample         Object
		Checked, Alert bool
	}
	if e = json.Unmarshal(raw, &cases); e != nil || len(cases) != 12 {
		t.Fatal(len(cases), e)
	}
	for i, c := range cases {
		if c.Prior.Due(c.Run, c.Now, 300) != c.Checked {
			t.Fatal("due", i)
		}
		if !c.Checked {
			continue
		}
		got := c.Prior.AfterProbe(c.Run, c.Now, c.Sample)
		if !reflect.DeepEqual(got, c.Want) || (got.Failures >= 3) != c.Alert {
			t.Fatalf("case %d: got %+v want %+v", i, got, c.Want)
		}
	}
}
