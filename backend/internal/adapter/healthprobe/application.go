// Package healthprobe supplements native readiness with the configured application check.
package healthprobe

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/readiness"
)

func WithApplication(native readiness.Probe, request HTTPRequest, auto func(context.Context, readiness.Object, readiness.Object) (string, error)) readiness.Probe {
	if native == nil {
		return nil
	}
	return func(ctx context.Context, executor, verification readiness.Object) (readiness.Object, error) {
		sample, err := native(ctx, executor, verification)
		if err != nil || sample["outcome"] != "healthy" {
			return sample, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		profile, _ := executor["health_check"].(readiness.Object)
		strategy := profile["strategy"]
		switch strategy {
		case nil, "none", "runtime_native", "helm_status":
			return sample, nil
		}
		result := maps.Clone(sample)
		ref, _ := executor["target_ref"].(readiness.Object)
		derived := ref["mode"] == "container" && (strategy == "http" || strategy == "tcp")
		containerAuto := (derived || strategy == "auto" && (ref["mode"] == "container" || ref["mode"] == "docker_compose")) && auto != nil
		groupReason := ""
		kind := executor["deployment_environment_type"]
		mode := ref["mode"]
		if strategy == "auto" || strategy == "http" || strategy == "tcp" {
			switch {
			case (kind == "docker" || kind == "podman") && mode == "docker_compose" && strategy != "auto":
				groupReason = "probe_host_unresolvable"
			case kind == "portainer" && mode == "portainer_stack" || kind == "kubernetes" && (mode == "kubernetes_workload" || mode == "helm_release"):
				groupReason = "probe_runtime_api_error"
				if mode == "kubernetes_workload" && strategy == "auto" && result[readiness.WorkloadAutoReady] == true {
					groupReason = "probe_passed"
				}
				delete(result, readiness.WorkloadAutoReady)
			}
		}
		if strategy != "manual_tcp" && strategy != "manual_http" && !containerAuto && groupReason == "" {
			result["outcome"], result["message"] = "unsupported", "Application probe required"
			return result, nil
		}
		timeout, _ := profile["attempt_timeout_seconds"].(json.Number)
		seconds, e := timeout.Int64()
		if e != nil || seconds < 1 || seconds > 86400 {
			return nil, readiness.ErrObservation
		}
		attempt, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
		defer cancel()
		var reason string
		if groupReason != "" {
			reason = groupReason
		} else if containerAuto {
			reason, err = auto(attempt, executor, verification)
			if err != nil {
				return nil, err
			}
		} else if strategy == "manual_http" {
			cfg, ok := readiness.ManualHTTP(profile["http"])
			if !ok || request == nil {
				return nil, readiness.ErrObservation
			}
			reason = HTTPAttempt(attempt, cfg, request)
		} else {
			host, port, ok := readiness.ManualTCPEndpoint(profile["tcp"])
			if !ok {
				return nil, readiness.ErrObservation
			}
			reason = TCPAttempt(attempt, host, port)
		}
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		status := "healthy"
		if reason != "probe_passed" {
			status = "pending"
			result["outcome"], result["message"] = status, reason
		}
		services, _ := sample["services"].([]any)
		result["services"] = append(slices.Clone(services), readiness.Object{"service": "Application probe", "method": strategy, "status": status, "message": reason})
		return result, nil
	}
}

// TCPAttempt checks only the supplied endpoint; a handshake is not an HTTP health check.
func TCPAttempt(ctx context.Context, host string, port int) string {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return tcpReason(err)
	}
	conn.Close()
	return "probe_passed"
}
func tcpReason(err error) string {
	var timeout net.Error
	var dns *net.DNSError
	switch {
	case errors.As(err, &timeout) && timeout.Timeout():
		return "probe_timeout"
	case errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET):
		return "probe_connection_refused"
	case errors.As(err, &dns):
		return "probe_dns_failure"
	default:
		return "probe_network_unreachable"
	}
}
