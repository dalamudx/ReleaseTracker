package deployplan

import (
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/channelrule"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/version"
	"reflect"
	"strings"
)

const (
	Unknown      = "version_unknown_requires_approval"
	Downgrade    = "version_downgrade_requires_approval"
	OutsideRange = "version_policy_requires_approval"
)

type direction struct {
	reason  string
	outside bool
}

func stable(s string) (version.Version, bool) {
	v, ok := version.Parse(s)
	return v, ok && !v.Prerelease()
}
func imageTag(s string) string {
	if s == "" || strings.Contains(s, "://") {
		return ""
	}
	name, _, _ := strings.Cut(s, "@")
	parts := strings.Split(name, "/")
	last := parts[len(parts)-1]
	i := strings.LastIndex(last, ":")
	if i < 0 {
		return ""
	}
	parts[len(parts)-1] = last[:i]
	for _, v := range parts {
		if v == "" || v == ".." || v == "." {
			return ""
		}
	}
	return last[i+1:]
}
func imageDirection(policy string, t Object, service any, current string, proofs []Object) direction {
	target, ok := t["target"].([]any)
	if !ok || len(target) != 2 {
		return direction{reason: Unknown}
	}
	var proof Object
	for _, p := range proofs {
		if reflect.DeepEqual(p["source_id"], t["source_id"]) && reflect.DeepEqual(p["channel_name"], t["channel"]) && reflect.DeepEqual(p["service"], service) && reflect.DeepEqual(p["target"], target) {
			proof = p
			break
		}
	}
	if proof["same_artifact"] == true {
		return direction{}
	}
	channel, _ := proof["channel"].(Object)
	pattern, _ := channel["include_pattern"].(string)
	rules, e := channelrule.Compile(pattern, "")
	if e != nil {
		return direction{reason: Unknown}
	}
	order := func(s string) (version.OrderKey, bool) {
		v, e := (version.Candidate{Kind: "container", Tag: s}).AuditKey(rules.Include)
		_, valid := stable(s)
		return v, e == nil && v.Family() != "" && (v.Family() == "extracted" || valid)
	}
	nextTag, _ := target[0].(string)
	next, ok := order(nextTag)
	if !ok {
		return direction{reason: Unknown}
	}
	tags, _ := proof["aliases"].([]any)
	if len(tags) == 0 {
		tags = []any{imageTag(current)}
	}
	var prev version.OrderKey
	var before version.Version
	for _, v := range tags {
		s, _ := v.(string)
		k, ok := order(s)
		if !ok {
			continue
		}
		if prev.Family() != "" && prev.CompareHistory(k) != 0 {
			return direction{reason: Unknown}
		}
		prev = k
		before, _ = stable(s)
	}
	if prev.Family() != next.Family() {
		return direction{reason: Unknown}
	}
	cmp := next.CompareHistory(prev)
	if cmp < 0 {
		return direction{reason: Downgrade}
	}
	if cmp == 0 {
		return direction{}
	}
	after, _ := stable(nextTag)
	return direction{outside: next.Family() == "extracted" || !before.InUpdateRange(after, policy)}
}

// VersionPolicyReason is only the version gate. A forward manual request cannot bypass other admission checks.
func VersionPolicyReason(p Object, ev Evidence) string {
	targets, _ := p["targets"].([]any)
	if len(targets) == 0 {
		return OutsideRange
	}
	policy, ok := p["auto_update_policy"].(string)
	if !ok {
		policy = "all"
	}
	manual := true
	if raw, exists := p["manual"]; exists {
		manual, ok = raw.(bool)
		if !ok {
			return OutsideRange
		}
	}
	unknown, down, outside := false, false, false
	collect := func(d direction) {
		down = down || d.reason == Downgrade
		unknown = unknown || d.reason == Unknown
		outside = outside || d.outside
	}
	for _, v := range targets {
		t, ok := v.(Object)
		if !ok {
			return Unknown
		}
		switch ev.Recovery {
		case "helm_revision":
			a, _ := ev.Configuration["current_chart_version"].(string)
			b, _ := t["chart_version"].(string)
			x, ok := stable(a)
			y, ok2 := stable(b)
			if !ok || !ok2 {
				unknown = true
			} else if y.Compare(x) < 0 {
				down = true
			} else {
				outside = outside || !x.InUpdateRange(y, policy)
			}
		case "container_config":
			cur, _ := ev.Configuration["current_image"].(string)
			collect(imageDirection(policy, t, nil, cur, ev.VersionEvidence))
		default:
			bindings, _ := p["policy_bindings"].([]any)
			current, _ := ev.Configuration["current_services"].(Object)
			matched := false
			for _, v := range bindings {
				b, ok := v.(Object)
				if !ok {
					return OutsideRange
				}
				if !reflect.DeepEqual(b["tracker_source_id"], t["source_id"]) || !reflect.DeepEqual(b["channel_name"], t["channel"]) {
					continue
				}
				s, ok := b["service"].(string)
				if !ok || s == "" {
					return OutsideRange
				}
				matched = true
				cur, _ := current[s].(string)
				collect(imageDirection(policy, t, s, cur, ev.VersionEvidence))
			}
			if !matched {
				return OutsideRange
			}
		}
	}
	if down {
		return Downgrade
	}
	if unknown {
		return Unknown
	}
	if !manual && policy != "all" && (outside || policy != "minor" && policy != "patch") {
		return OutsideRange
	}
	return ""
}
