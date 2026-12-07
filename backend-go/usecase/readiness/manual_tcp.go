package readiness

import "strings"

// ManualTCPEndpoint reads the operator's single saved TCP target, never a URL or a list of ports.
func ManualTCPEndpoint(value any) (string, int, bool) {
	tcp := object(value)
	host := strings.TrimSpace(text(tcp["host"]))
	port, ok := nativeInteger(tcp["port"])
	if len(tcp) != 2 || host == "" || len([]rune(host)) > 253 || strings.Contains(host, "/") || !ok || port < 1 || port > 65535 {
		return "", 0, false
	}
	return host, int(port), true
}
