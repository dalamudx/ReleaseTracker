package deployenv

import (
	"encoding/json"
	"errors"
	"strings"
)

var ErrConnectionMissing = errors.New("Deployment environment not found")

var ErrNoConfiguredNamespace = errors.New("no namespace is configured for this deployment environment")
var ErrSelectNamespace = errors.New("namespace is required when multiple namespaces are configured")
var ErrOutsideNamespace = errors.New("namespace is not configured for this deployment environment")

// ProbeDraft includes only fields that can influence a read-only discovery request. Caller-supplied secrets are never accepted.
type ProbeDraft struct {
	ID         *int64          `json:"id"`
	Kind       *string         `json:"type"`
	Config     json.RawMessage `json:"config"`
	Credential json.RawMessage `json:"credential_id"`
}

func ValidateProbe(m Material) error {
	for k, v := range m.Config {
		switch k {
		case "operation_policy":
			if v == nil {
				continue
			}
			p, ok := v.(map[string]any)
			if !ok {
				return ErrMaterial
			}
			for key, n := range p {
				lo, hi := int64(1), int64(600)
				switch key {
				case "read_retries":
					lo, hi = 0, 3
				case "read_timeout_seconds", "write_timeout_seconds":
				default:
					return ErrMaterial
				}
				if !probeInteger(n, lo, hi) {
					return ErrMaterial
				}
			}
		case "context", "namespace", "namespaces", "in_cluster":
			if m.Kind != "kubernetes" {
				return ErrMaterial
			}
			switch k {
			case "namespaces":
				xs, ok := v.([]any)
				if !ok {
					return ErrMaterial
				}
				for _, x := range xs {
					if !probeString(x) {
						return ErrMaterial
					}
				}
			case "in_cluster":
				if _, ok := v.(bool); !ok {
					return ErrMaterial
				}
			default:
				if !probeString(v) {
					return ErrMaterial
				}
			}
		case "base_url", "endpoint_name", "endpoint_id":
			if m.Kind != "portainer" {
				return ErrMaterial
			}
			if k == "endpoint_id" {
				if !probeInteger(v, 1, 1<<63-1) {
					return ErrMaterial
				}
			} else if !probeString(v) {
				return ErrMaterial
			}
		default:
			return ErrMaterial
		}
	}
	if m.Kind == "portainer" && !probeString(m.Config["base_url"]) {
		return ErrMaterial
	}
	if m.CredentialID == nil && (m.Kind != "kubernetes" || m.Config["in_cluster"] != true) {
		return ErrMissingCredential
	}
	return nil
}
func probeInteger(v any, lo, hi int64) bool {
	n, ok := v.(json.Number)
	if !ok {
		return false
	}
	i, e := n.Int64()
	return e == nil && i >= lo && i <= hi
}
func probeString(v any) bool { s, ok := v.(string); return ok && strings.TrimSpace(s) != "" }

// ConfiguredNamespaces preserves the release's precedence: a nonempty list overrides the single namespace.
func ConfiguredNamespaces(cfg map[string]any) []string {
	var out []string
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	switch v := cfg["namespaces"].(type) {
	case []any:
		for _, n := range v {
			s, _ := n.(string)
			add(s)
		}
	case []string:
		for _, s := range v {
			add(s)
		}
	}
	if len(out) == 0 {
		s, _ := cfg["namespace"].(string)
		add(s)
	}
	return out
}
