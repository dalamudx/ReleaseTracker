package readiness

import "strings"

// ManualTCPEndpoint reads the operator's single saved TCP target, never a URL or a list of ports.
func ManualTCPEndpoint(value any) (string, int, bool) {
	return TCPSettings(value, true)
}

func TCPSettings(value any, requireHost bool) (string, int, bool) {
	tcp := object(value)
	host := strings.TrimSpace(text(tcp["host"]))
	port, ok := nativeInteger(tcp["port"])
	for k := range tcp {
		if k != "host" && k != "port" {
			return "", 0, false
		}
	}
	if (requireHost || tcp["host"] != nil) && host == "" || len([]rune(host)) > 253 || strings.Contains(host, "/") || !ok || port < 1 || port > 65535 {
		return "", 0, false
	}
	return host, int(port), true
}
