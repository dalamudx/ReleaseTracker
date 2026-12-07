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

func WithApplication(native readiness.Probe) readiness.Probe {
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
		if strategy != "manual_tcp" {
			result["outcome"], result["message"] = "unsupported", "Application probe required"
			return result, nil
		}
		host, port, ok := readiness.ManualTCPEndpoint(profile["tcp"])
		timeout, _ := profile["attempt_timeout_seconds"].(json.Number)
		seconds, e := timeout.Int64()
		if !ok || e != nil || seconds < 1 || seconds > 86400 {
			return nil, readiness.ErrObservation
		}
		attempt, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
		defer cancel()
		conn, err := (&net.Dialer{}).DialContext(attempt, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		if err == nil {
			conn.Close()
		}
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		status, reason := "healthy", "probe_passed"
		if err != nil {
			status = "pending"
			reason = tcpReason(err)
			result["outcome"], result["message"] = status, reason
		}
		services, _ := sample["services"].([]any)
		result["services"] = append(slices.Clone(services), readiness.Object{"service": "Application probe", "method": "manual_tcp", "status": status, "message": reason})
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
