package deployplan

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
)

var imageDigest = regexp.MustCompile(`^(?:sha256:)?[a-f0-9]{64}$`)

func chartDigest(s string) string {
	s = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "sha256:")
	if len(s) != 64 || !imageDigest.MatchString(s) {
		return ""
	}
	return "sha256:" + s
}

// AlreadyCurrent requires a complete, empty adapter diff and positive evidence for the frozen targets.
func AlreadyCurrent(p Object, ev Evidence) bool {
	if ev.Runtime == "" || ev.Target == "" || ev.ConfigurationDiff["truncated"] != false {
		return false
	}
	switch lines := ev.ConfigurationDiff["lines"].(type) {
	case []recovery.Line:
		if len(lines) != 0 {
			return false
		}
	case []any:
		if len(lines) != 0 {
			return false
		}
	default:
		return false
	}
	// Version alone cannot establish that the saved Helm receipt belongs to this installation.
	if ev.Recovery == "helm_revision" {
		uid, _ := ev.Configuration["helm_revision_uid"].(string)
		digest, _ := ev.Configuration["current_chart_digest"].(string)
		if uid == "" || chartDigest(digest) == "" {
			return false
		}
	}
	return TargetsVerified(p, ev)
}

// TargetsVerified requires artifact evidence for each service bound to every frozen coordinate.
func TargetsVerified(payload Object, ev Evidence) bool {
	targets, _ := payload["targets"].([]any)
	if len(targets) == 0 {
		return false
	}
	for _, row := range targets {
		t, ok := row.(Object)
		if !ok {
			return false
		}
		if ev.Recovery == "helm_revision" {
			version, ok := t["chart_version"].(string)
			if !ok || version == "" || ev.Configuration["current_chart_version"] != version {
				return false
			}
			if t["chart_digest"] != nil && t["chart_digest"] != "" {
				digest, _ := t["chart_digest"].(string)
				if chartDigest(digest) == "" || ev.Configuration["current_chart_digest"] != chartDigest(digest) {
					return false
				}
			}
			continue
		}
		desired, ok := t["target"].([]any)
		if !ok || len(desired) != 2 {
			return false
		}
		tag, _ := desired[0].(string)
		digest, _ := desired[1].(string)
		if tag == "" || !imageDigest.MatchString(digest) {
			return false
		}
		source, ok := t["source_id"].(json.Number)
		if !ok {
			return false
		}
		id, e := source.Int64()
		channel, _ := t["channel"].(string)
		if e != nil || id <= 0 || channel == "" {
			return false
		}
		services := []any{nil}
		if ev.Recovery != "container_config" {
			services = nil
			bindings, _ := payload["policy_bindings"].([]any)
			for _, raw := range bindings {
				b, ok := raw.(Object)
				if !ok {
					return false
				}
				if b["tracker_source_id"] == source && b["channel_name"] == channel && reflect.DeepEqual(b["deploy_alias"], t["deploy_alias"]) {
					name, ok := b["service"].(string)
					if !ok || name == "" {
						return false
					}
					services = append(services, name)
				}
			}
		}
		if len(services) == 0 {
			return false
		}
		for _, s := range services {
			match := false
			for _, p := range ev.VersionEvidence {
				if p["source_id"] == source && p["channel_name"] == channel && p["service"] == s && reflect.DeepEqual(p["target"], desired) && p["same_artifact"] == true {
					match = true
					break
				}
			}
			if !match {
				return false
			}
		}
	}
	return true
}
