package healthprobe

import (
	"context"
	"errors"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/outboundhttp"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/readiness"
)

type HTTPRequest func(context.Context, string, string, map[string]string, bool) (outboundhttp.Response, error)

func httpAttempt(ctx context.Context, c readiness.ManualHTTPConfig, request HTTPRequest) string {
	if c.Port == nil {
		return "probe_host_unresolvable"
	}
	host := c.Host
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	url := c.Scheme + "://" + net.JoinHostPort(host, strconv.Itoa(*c.Port)) + c.Path
	r, e := request(ctx, c.Method, url, c.Headers, !c.SkipVerify)
	if e != nil {
		switch {
		case errors.Is(e, context.DeadlineExceeded):
			return "probe_timeout"
		case errors.Is(e, outboundhttp.ErrDestination):
			return "probe_host_unresolvable"
		case errors.Is(e, outboundhttp.ErrDNS):
			return "probe_dns_failure"
		case errors.Is(e, outboundhttp.ErrTLS):
			return "probe_tls_error"
		case errors.Is(e, outboundhttp.ErrRefused):
			return "probe_connection_refused"
		case errors.Is(e, outboundhttp.ErrNetwork):
			return "probe_network_unreachable"
		default:
			return "probe_other"
		}
	}
	if c.Codes != nil && !slices.Contains(c.Codes, r.Status) || c.Codes == nil && (r.Status < 200 || r.Status >= 400) {
		return "probe_status_mismatch"
	}
	if !c.MatchesBody(r.Body) {
		return "probe_body_mismatch"
	}
	if ctx.Err() != nil {
		return "probe_timeout"
	}
	return "probe_passed"
}
