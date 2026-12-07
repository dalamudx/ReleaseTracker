package readiness

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/pyregex"
	py "github.com/magnetde/starlark-re/regex"
	"golang.org/x/text/encoding/unicode"
)

// ManualHTTPConfig is the frozen, single-destination application check, not a runtime-derived endpoint.
type ManualHTTPConfig struct {
	Path       string            `json:"path"`
	Host       string            `json:"host"`
	Port       *int              `json:"port"`
	Scheme     string            `json:"scheme"`
	Method     string            `json:"method"`
	Codes      []int             `json:"expected_status_codes"`
	Pattern    *string           `json:"expected_body_regex"`
	Headers    map[string]string `json:"headers"`
	SkipVerify bool              `json:"tls_skip_verify"`
	regex      py.Engine
}

func ManualHTTP(value any) (ManualHTTPConfig, bool) {
	return HTTPSettings(value, true)
}

func HTTPSettings(value any, requireHost bool) (ManualHTTPConfig, bool) {
	c := ManualHTTPConfig{Scheme: "http", Method: "GET", Headers: map[string]string{}}
	m := object(value)
	for k, v := range m {
		switch k {
		case "host":
			if v == nil && requireHost {
				return c, false
			}
		case "path", "scheme", "method", "tls_skip_verify":
			if v == nil {
				return c, false
			}
		case "headers":
			if v != nil {
				h, ok := v.(map[string]any)
				if !ok {
					return c, false
				}
				for _, val := range h {
					if _, ok := val.(string); !ok {
						return c, false
					}
				}
			}
		case "port", "expected_status_codes", "expected_body_regex":
		default:
			return c, false
		}
	}
	raw, e := json.Marshal(m)
	if e != nil || json.Unmarshal(raw, &c) != nil {
		return c, false
	}
	c.Host = strings.TrimSpace(c.Host)
	if (requireHost || m["host"] != nil) && c.Host == "" || utf8.RuneCountInString(c.Host) > 253 || strings.ContainsAny(c.Host, "/?#@%\r\n\x00") || !strings.HasPrefix(c.Path, "/") || utf8.RuneCountInString(c.Path) > 2048 || c.Scheme != "http" && c.Scheme != "https" || c.Method != "GET" && c.Method != "HEAD" {
		return c, false
	}
	if c.Port != nil {
		p := *c.Port
		if !(c.Scheme == "http" && (p == 80 || p == 8080) || c.Scheme == "https" && (p == 443 || p == 8443 || p == 9443)) {
			return c, false
		}
	}
	if c.Codes != nil && (len(c.Codes) == 0 || len(c.Codes) > 20) {
		return c, false
	}
	for _, n := range c.Codes {
		if n < 100 || n > 599 {
			return c, false
		}
	}
	if c.Headers == nil {
		c.Headers = map[string]string{}
	}
	if len(c.Headers) > 50 {
		return c, false
	}
	for k, v := range c.Headers {
		switch strings.ToLower(k) {
		case "host", "content-length", "transfer-encoding", "connection", "accept-encoding":
			return c, false
		}
		if utf8.RuneCountInString(k) > 1024 || utf8.RuneCountInString(v) > 1024 || strings.ContainsAny(v, "\r\n") {
			return c, false
		}
	}
	if c.Pattern != nil {
		if utf8.RuneCountInString(*c.Pattern) > 1024 {
			return c, false
		}
		c.regex, _, e = pyregex.Compile(*c.Pattern, 0)
		if e != nil {
			return c, false
		}
	}
	return c, true
}

func (c ManualHTTPConfig) MatchesBody(body []byte) bool {
	if c.regex == nil {
		return true
	}
	decoded, err := unicode.UTF8.NewDecoder().Bytes(body)
	if err != nil {
		return false
	}
	runes := []rune(string(decoded))
	s := string(runes[:min(len(runes), 8192)])
	m, e := c.regex.BuildInput(s, len(s)).Find(0, false, nil)
	return e == nil && m != nil
}
