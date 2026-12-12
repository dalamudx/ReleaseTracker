package readiness

import (
	"encoding/json"
	"strconv"
	"strings"
)

// WatchState is the public runtime_health.<executor> setting, not deployment history.
type WatchState struct {
	RunID        int64        `json:"run_id"`
	Checked      float64      `json:"checked_at"`
	Outcome      string       `json:"outcome"`
	Failures     int          `json:"failures"`
	Incident     *json.Number `json:"incident"`
	PodStability *string      `json:"pod_stability"`
}

func (s WatchState) Due(run int64, now float64, interval int) bool {
	return interval >= 300 && interval <= 86400 && (s.RunID != run || now >= s.Checked+float64(interval))
}

// AfterProbe accepts the runtime result, but never stores its raw error or service data.
func (s WatchState) AfterProbe(run int64, now float64, sample Object) WatchState {
	if s.RunID != run {
		s = WatchState{}
	}
	out := WatchState{RunID: run, Checked: now}
	out.Outcome, _ = sample["outcome"].(string)
	switch out.Outcome {
	case "healthy", "pending", "unhealthy", "unknown", "superseded":
	default:
		out.Outcome = "unknown"
	}
	if pod, ok := sample["pod_stability"].(string); ok {
		out.PodStability = &pod
		if out.Outcome == "healthy" && pod != "" && s.PodStability != nil && pod != *s.PodStability {
			out.Outcome = "pending"
		}
	}
	if out.Outcome != "healthy" {
		out.Failures = s.Failures + 1
		out.Incident = s.Incident
		if out.Incident == nil {
			// Preserve the released incident timestamp's spelling in the durable alert key.
			raw := strconv.FormatFloat(now, 'f', -1, 64)
			if !strings.Contains(raw, ".") {
				raw += ".0"
			}
			stamp := json.Number(raw)
			out.Incident = &stamp
		}
	}
	return out
}
