package readiness

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"
)

func TestDeadlinePreservesUnknownReason(t *testing.T) {
	o := Observation{
		Executor:     Object{"health_check": Object{"readiness_attempt_timeout_seconds": 5, "readiness_interval_seconds": 5}},
		Verification: Object{}, Deadline: 10,
		Previous: Object{"outcome": "unknown", "message": "helm_release_identity_unverified"},
	}
	dec, err := Evaluate(t.Context(), o, func() time.Time { return time.Unix(10, 0) }, func(context.Context, Object, Object) (Object, error) {
		t.Fatal("unexpected probe after deadline")
		return nil, nil
	})
	if err != nil || dec.State != "finalizing" || dec.Outcome != "unknown" || dec.Result["message"] != o.Previous["message"] {
		t.Fatal(dec, err)
	}
}

func TestReleasedTransitions(t *testing.T) {
	p := os.Getenv("RT_READINESS_CASES")
	if p == "" {
		t.Skip("requires released observer oracle")
	}
	b, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	var cases []struct {
		Label       string
		At          int64
		Calls       int
		Sample      Object
		Observation Observation
		Decision    Decision
	}
	if e = json.Unmarshal(b, &cases); e != nil || len(cases) != 14 {
		t.Fatal(e, len(cases))
	}
	for _, v := range cases {
		t.Run(v.Label, func(t *testing.T) {
			calls := 0
			result, e := Evaluate(t.Context(), v.Observation, func() time.Time { return time.Unix(v.At, 0) }, func(context.Context, Object, Object) (Object, error) {
				calls++
				if v.Sample == nil {
					return nil, errors.New("private fixture error")
				}
				if v.Sample["services"] == nil {
					v.Sample["services"] = []any{}
				}
				return v.Sample, nil
			})
			if e != nil || calls != v.Calls {
				t.Fatal(calls, e)
			}
			raw, e := json.Marshal(result)
			if e != nil {
				t.Fatal(e)
			}
			var got Decision
			if e = json.Unmarshal(raw, &got); e != nil || !reflect.DeepEqual(got, v.Decision) {
				t.Fatalf("%s: got %+v want %+v", v.Label, got, v.Decision)
			}
		})
	}
}
