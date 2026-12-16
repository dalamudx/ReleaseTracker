package task

import (
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strings"
)

type object = map[string]any

var authText = regexp.MustCompile(`(?i)(?:bearer|basic|token)\s+\S+|eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`)
var urlText = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://\S+`)
var keyText = regexp.MustCompile(`(?i)(password|secret|token|api[_-]?key)\s*[:=]\s*\S+`)
var safeService = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_./-]{0,127}$`)

func noticeText(v any) any {
	switch x := v.(type) {
	case string:
		s := authText.ReplaceAllString(x, "***REDACTED***")
		s = urlText.ReplaceAllString(s, "[redacted URL]")
		s = keyText.ReplaceAllString(s, "$1=[redacted]")
		r := []rune(s)
		return string(r[:min(500, len(r))])
	case bool, int64, int, float64, json.Number:
		return x
	default:
		return nil
	}
}
func noticeEnum(v any, values ...string) string {
	s, _ := v.(string)
	if slices.Contains(values, s) {
		return s
	}
	return "unknown"
}

// ReadinessNotice projects only allowlisted metadata. Probe bodies, headers, raw errors, and runtime configuration must never be copied into durable delivery intent.
func ReadinessNotice(meta object, services []any, health object) object {
	out := object{}
	for _, k := range strings.Fields("entity executor_id executor_name tracker_name tracker_source_id deployment_environment_type target_mode run_id status started_at finished_at from_version to_version") {
		if v, ok := meta[k]; ok {
			out[k] = noticeText(v)
		}
	}
	status, _ := out["status"].(string)
	out["message"] = "Deployment result: " + status
	methods := strings.Fields("runtime_native runtime_state kubernetes_rollout helm_status http tcp")
	rows := []any{}
	for _, r := range services[:min(100, len(services))] {
		s, ok := r.(object)
		if !ok {
			continue
		}
		rows = append(rows, object{"service": noticeText(s["service"]), "from_version": noticeText(s["from_version"]), "to_version": noticeText(s["to_version"]), "status": noticeEnum(s["status"], "success", "failed", "skipped", "healthy", "unhealthy", "pending", "timeout"), "method": noticeEnum(s["method"], methods...)})
	}
	if meta["entity"] == "executor_health_recheck" {
		out["message"] = "Read-only readiness recheck: " + status
	} else {
		out["services"] = rows
	}
	if health == nil || health["performed"] == false {
		out["health_check"] = object{"performed": false, "outcome": "not_performed"}
		return out
	}
	h := object{"performed": true, "scope": "runtime readiness only; business health not verified", "strategy": "runtime_native", "failure_policy": noticeEnum(health["failure_policy"], "mark_failed", "mark_degraded")}
	outcome := noticeEnum(health["outcome"], "healthy", "unhealthy", "error", "unknown", "timeout", "unsupported", "superseded")
	detail, _ := health["probe_diagnostics"].(object)
	for _, v := range []any{health["last_error"], health["error_category"], detail["error_category"]} {
		s, _ := v.(string)
		s = strings.ToLower(s)
		if (outcome == "unknown" || outcome == "unhealthy" || outcome == "error") && (strings.Contains(s, "timeout") || strings.Contains(s, "timed out")) {
			outcome = "timeout"
		}
	}
	h["outcome"] = outcome
	if ss, ok := health["services"].([]any); ok {
		rows := []any{}
		for _, v := range ss {
			svc, ok := v.(object)
			if !ok {
				continue
			}
			name, _ := svc["service"].(string)
			if !safeService.MatchString(name) {
				name = "[redacted service]"
			}
			rows = append(rows, object{"service": name, "status": noticeEnum(svc["status"], "healthy", "unhealthy", "pending", "timeout", "unknown", "unsupported", "superseded", "skipped", "error"), "method": noticeEnum(svc["method"], methods...)})
		}
		h["services"] = rows
		h["service_count"] = len(rows)
	}
	for _, k := range strings.Fields("attempt_count duration_seconds elapsed_seconds update_duration_seconds total_duration_seconds") {
		n, ok := health[k].(json.Number)
		if !ok {
			continue
		}
		f, e := n.Float64()
		if e == nil && f >= 0 && !math.IsNaN(f) && !math.IsInf(f, 0) {
			h[k] = n
		}
	}
	v, present := detail["health"]
	h["native_health_absent"] = health["native_health_absent"] == true || present && v == nil
	out["health_check"] = h
	return out
}
