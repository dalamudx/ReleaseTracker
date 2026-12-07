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

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/readiness"
)

func WithApplication(native readiness.Probe, request HTTPRequest) readiness.Probe {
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
		if strategy != "manual_tcp" && strategy != "manual_http" {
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
		reason := "probe_passed"
		if strategy == "manual_http" {
			cfg, ok := readiness.ManualHTTP(profile["http"])
			if !ok || request == nil {
				return nil, readiness.ErrObservation
			}
			reason = httpAttempt(attempt, cfg, request)
		} else {
			host, port, ok := readiness.ManualTCPEndpoint(profile["tcp"])
			if !ok {
				return nil, readiness.ErrObservation
			}
			conn, err := (&net.Dialer{}).DialContext(attempt, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
			if err != nil {
				reason = tcpReason(err)
			} else {
				conn.Close()
			}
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
