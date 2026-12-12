package readiness

import (
	"context"
	"testing"
	"time"
)

func TestManifestObservationDeadline(t *testing.T) {
	for _, recover := range []bool{false, true} {
		now := int64(1)
		o := Observation{Executor: Object{"target_ref": Object{"mode": "kubernetes_workload"}, "health_check": Object{"readiness_interval_seconds": 1, "readiness_attempt_timeout_seconds": 1, "readiness_stable_seconds": 1}}, Verification: Object{}, Started: 1, Deadline: 4}
		calls := 0
		probe := func(context.Context, Object, Object) (Object, error) {
			calls++
			if now > 1 && recover {
				return Object{"outcome": "healthy", "pod_stability": "same-pod"}, nil
			}
			return Object{"outcome": "unknown", "message": ImageUnverified}, nil
		}
		for ; now <= 4; now++ {
			d, e := Evaluate(t.Context(), o, func() time.Time { return time.Unix(now, 0) }, probe)
			if e != nil {
				t.Fatal(e)
			}
			if d.State == "finalizing" {
				if recover && (now != 3 || d.Outcome != "healthy") || !recover && (now != 4 || d.Outcome != "unknown" || d.Result["message"] != ImageUnverified) {
					t.Fatal(now, d)
				}
				break
			}
			o.Previous, o.Verification, o.Stable = d.Result, d.Verification, d.Stable
		}
		if calls != 3 || now > 4 {
			t.Fatal("unexpected number of observations", calls, now)
		}
	}
}
