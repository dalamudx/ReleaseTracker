package readiness

import (
	"encoding/json"
	"regexp"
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
	RunningOnly  bool         `json:"running_only,omitempty"`
	Services     []string     `json:"services,omitempty"`
	Reason       string       `json:"reason,omitempty"`
}

func (s WatchState) Due(run int64, now float64, interval int) bool {
	return interval >= 300 && interval <= 86400 && (s.RunID != run || now >= s.Checked+float64(interval))
}

var watchService = regexp.MustCompile(`^[a-zA-Z0-9_./-]{1,253}$`)

// Keep only adapter-defined reason codes, never raw transport or application errors.
func watchReason(message any) string {
	s, _ := message.(string)
	switch s {
	case "probe_timeout", "probe_connection_refused", "probe_dns_failure", "probe_tls_error", "probe_network_unreachable", "probe_host_unresolvable", "probe_status_mismatch", "probe_body_mismatch", "probe_runtime_api_error", "probe_other",
		"image_pull_retrying", "image_digest_mismatch", ImageUnverified, "invalid_image", "container_start_failed", "oom_killed":
		return s
	case "Waiting for controller rollout", "Waiting for helm release revision convergence":
		return "rollout_pending"
	case "Waiting for submitted Pods", "Waiting for replacement Pods", "Waiting for all owned replicas", "Container not ready":
		return "pods_pending"
	case "Helm workload identity or image changed":
		return "helm_workload_changed"
	case "target container unhealthy or stopped":
		return "container_unhealthy"
	case "target container restarted after submission":
		return "container_restarted"
	case "target container not ready", "configured healthcheck has not reported status":
		return "container_pending"
	case "Helm deployment target changed", "Intervening helm release revision detected", "Helm release version or UID drifted":
		return "helm_target_changed"
	case "helm_release_identity_unverified":
		return "helm_identity_unverified"
	}
	return ""
}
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
	rows, _ := sample["services"].([]any)
	out.Reason = watchReason(sample["message"])
	applicationPassed := false
	for _, raw := range rows {
		row := object(raw)
		if row["method"] == "runtime_state" {
			out.RunningOnly = true
		}
		if row["service"] == "Application probe" && row["status"] == "healthy" && (row["method"] == "manual_http" || row["method"] == "manual_tcp") {
			applicationPassed = true
		}
		if row["status"] == "healthy" {
			continue
		}
		if out.Reason == "" {
			out.Reason = watchReason(row["message"])
		}
		if name, _ := row["service"].(string); len(out.Services) < 16 && watchService.MatchString(name) {
			out.Services = append(out.Services, name)
		}
	}
	out.RunningOnly = out.RunningOnly && !applicationPassed
	if out.Outcome != "healthy" {
		if sample == nil {
			out.Reason = "inspection_failed"
		} else if sample["outcome"] == "healthy" {
			out.Reason = "pods_changed"
		}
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
