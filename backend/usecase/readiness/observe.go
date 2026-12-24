// Package readiness advances an observation; it has no access to a deployment writer.
package readiness

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"reflect"
	"strings"
	"time"
)

type Object = map[string]any

const ImageUnverified = "image_digest_unverified"

var ErrObservation = errors.New("invalid_readiness_observation")

type Probe func(context.Context, Object, Object) (Object, error)
type Observation struct {
	Recheck                          bool
	Executor, Verification, Previous Object
	Started, Deadline                float64
	Stable                           *float64
}
type Decision struct {
	State, Outcome       string
	Result, Verification Object
	Deadline, Due        float64
	Stable               *float64
}

func number(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case json.Number:
		x, _ := n.Float64()
		return x
	case int:
		return float64(n)
	default:
		return 0
	}
}
func tenths(v float64) float64 { return math.RoundToEven(v*10) / 10 }

// Evaluate uses fresh pull evidence at the deadline; transport errors are observations, not retryable deployments.
func Evaluate(ctx context.Context, o Observation, clock func() time.Time, probe Probe) (Decision, error) {
	if e := ctx.Err(); e != nil {
		return Decision{}, e
	}
	profile, _ := o.Executor["health_check"].(Object)
	ref, _ := o.Executor["target_ref"].(Object)
	interval, stableFor, budget := number(profile["readiness_interval_seconds"]), number(profile["readiness_stable_seconds"]), number(profile["readiness_attempt_timeout_seconds"])
	if interval < 1 || interval > 3600 || stableFor < 0 || stableFor > 3600 || budget < 1 || budget > 3600 || o.Deadline <= o.Started || o.Verification == nil || probe == nil {
		return Decision{}, ErrObservation
	}
	now := func() float64 { t := clock(); return float64(t.Unix()) + float64(t.Nanosecond())/1e9 }
	at := now()
	v := maps.Clone(o.Verification)
	deadline := o.Deadline
	grace := number(v["pull_grace_seconds"])
	if grace < 0 || grace > 3600 {
		return Decision{}, ErrObservation
	}
	kube := ref["mode"] == "kubernetes_workload"
	expired := at >= deadline
	refresh := expired && kube && grace > 0 && o.Previous["outcome"] == "pending" && o.Previous["retryable_pull"] == true
	var result Object
	if !expired || refresh {
		if !expired {
			budget = min(budget, deadline-at)
		}
		p, cancel := context.WithTimeout(ctx, time.Duration(budget*float64(time.Second)))
		r, e := probe(p, o.Executor, maps.Clone(v))
		failed := e != nil || r == nil || p.Err() != nil && !(r["outcome"] == "pending" && r["message"] == "probe_timeout")
		cancel()
		if e := ctx.Err(); e != nil {
			return Decision{}, e
		}
		if failed {
			result = Object{"outcome": "unknown", "services": []any{}, "message": "Runtime observation unavailable"}
			if kube && e == nil && r["outcome"] == "unknown" && r["message"] == ImageUnverified {
				result["message"] = ImageUnverified
			}
		} else {
			result = maps.Clone(r)
		}
		if refresh && result["outcome"] == "pending" && result["retryable_pull"] != true {
			result["outcome"] = "timeout"
			result["message"] = "Readiness deadline exceeded"
		}
	} else {
		result = maps.Clone(o.Previous)
		if result == nil {
			result = Object{}
		}
		if result["outcome"] != "unknown" {
			result["outcome"] = "timeout"
		}
		if message, _ := result["message"].(string); message == "" || result["outcome"] != "unknown" && !strings.HasPrefix(message, "probe_") {
			result["message"] = "Readiness deadline exceeded"
		}
	}
	at = now()
	if update, ok := result["verification_update"].(Object); ok {
		if target, ok := update["target"].(Object); ok {
			v["target"] = target
		}
	}
	delete(result, "verification_update")
	outcome, _ := result["outcome"].(string)
	switch outcome {
	case "pending", "healthy", "unhealthy", "timeout", "superseded", "unsupported", "unknown":
	default:
		outcome = "unknown"
		result = Object{"message": "Runtime observation unavailable", "services": []any{}}
	}
	if at >= deadline && kube && grace > 0 && v["initial_deadline"] == nil && (outcome == "pending" && result["retryable_pull"] == true || outcome == "healthy" && (refresh || result["retryable_pull"] == true)) {
		v["initial_deadline"] = deadline
		deadline += grace
		if outcome == "pending" {
			result["message"] = "image_pull_retrying"
		}
	}
	if v["initial_deadline"] != nil && outcome == "healthy" {
		result["late_recovery"] = true
		result["message"] = "readiness_recovered"
	}
	elapsed := max(0, tenths(at-o.Started))
	result["elapsed_seconds"] = elapsed
	result["duration_seconds"] = elapsed
	if !o.Recheck {
		update := number(v["update_duration_seconds"])
		result["update_duration_seconds"] = update
		result["total_duration_seconds"] = tenths(update + elapsed)
	}
	result["performed"] = true
	result["strategy"] = "runtime_native"
	result["native_health_absent"] = false
	services, _ := result["services"].([]any)
	for _, s := range services {
		if m, ok := s.(Object); ok && m["method"] == "runtime_state" {
			result["native_health_absent"] = true
		}
	}
	stable := o.Stable
	if pod := result["pod_stability"]; pod != nil {
		if !reflect.DeepEqual(v["pod_stability"], pod) {
			stable = nil
		}
		v["pod_stability"] = pod
	}
	if outcome == "healthy" {
		if stable == nil {
			stable = &at
		}
		if at-*stable < stableFor {
			outcome = "pending"
			result["message"] = "Ready; confirming stability"
		}
	} else {
		stable = nil
	}
	if outcome == "healthy" && at > deadline {
		outcome = "timeout"
		result["message"] = "Readiness deadline exceeded"
	}
	state := "finalizing"
	if outcome == "pending" || outcome == "unknown" {
		if at < deadline {
			state = "waiting"
		} else if outcome == "pending" {
			outcome = "timeout"
		}
	}
	result["outcome"] = outcome
	if v["initial_deadline"] != nil {
		interval = min(120, max(30, interval))
	}
	if state == "waiting" {
		result["timeout_seconds"] = tenths(deadline - o.Started)
	} else {
		delete(result, "timeout_seconds")
	}
	if stable != nil && state == "waiting" {
		interval = min(interval, *stable+stableFor-at)
	}
	return Decision{state, outcome, result, v, deadline, min(deadline, at+interval), stable}, nil
}
