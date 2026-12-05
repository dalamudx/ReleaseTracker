// Package deployplan compares private runtime evidence to one frozen deployment request. A fingerprint is not permission to write.
package deployplan

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/legacyjson"
	"slices"
	"strings"
)

type Object = map[string]any

var ErrEvidence = errors.New("target_evidence_unavailable")

const prefix = "releasetracker.io/"

type Evidence struct {
	Runtime           string   `json:"runtime_identity"`
	Target            string   `json:"target_identity"`
	Configuration     Object   `json:"configuration"`
	Markers           []Object `json:"markers"`
	Recovery          string   `json:"recovery"`
	VersionEvidence   []Object `json:"version_evidence"`
	DesiredHash       *string  `json:"desired_configuration_hash"`
	ConfigurationDiff Object   `json:"configuration_diff,omitempty"`
	PreRolloutHash    *string  `json:"pre_rollout_hash,omitempty"`
	ConfigurationHash *string  `json:"configuration_hash,omitempty"`
	BaselineTaskID    *int64   `json:"baseline_task_id,omitempty"`
}
type Review struct{ IdentityKey, EvidenceHash, Fingerprint string }

func digest(v any) (string, error) {
	raw, e := legacyjson.Compact(v)
	if e != nil {
		return "", ErrEvidence
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:]), nil
}
func ReviewTask(id int64, payload Object, ev Evidence) (Review, error) {
	if id <= 0 || ev.Runtime == "" || ev.Target == "" || len(ev.Configuration) == 0 || payload["config_identity"] == nil || !slices.Contains([]string{"container_config", "compose_config", "stack_config", "workload_images", "helm_revision", "ssh_files"}, ev.Recovery) {
		return Review{}, ErrEvidence
	}
	identity, e := digest([]any{ev.Runtime, ev.Target})
	if e != nil {
		return Review{}, e
	}
	evidence, e := digest(ev.Configuration)
	if e != nil {
		return Review{}, e
	}
	type pair struct {
		key    string
		marker Object
	}
	ms := make([]pair, 0, len(ev.Markers))
	for _, m := range ev.Markers {
		s, e := legacyjson.Sorted(m, true)
		if e != nil {
			return Review{}, ErrEvidence
		}
		ms = append(ms, pair{s, m})
	}
	slices.SortStableFunc(ms, func(a, b pair) int { return strings.Compare(a.key, b.key) })
	markers := make([]any, len(ms))
	for i, m := range ms {
		markers[i] = m.marker
	}
	proof := make([]any, len(ev.VersionEvidence))
	for i, v := range ev.VersionEvidence {
		proof[i] = v
	}
	var desired any
	if ev.DesiredHash != nil {
		desired = *ev.DesiredHash
	}
	def := func(k string, fallback any) any {
		if v, ok := payload[k]; ok {
			return v
		}
		return fallback
	}
	finger, e := digest(Object{"schema": 3, "task_id": id, "config_identity": payload["config_identity"], "targets": def("targets", []any{}), "selection_revision": payload["selection_revision"], "version_policy": def("auto_update_policy", "all"), "policy_bindings": def("policy_bindings", []any{}), "identity": identity, "evidence": evidence, "desired_configuration": desired, "version_evidence": proof, "markers": markers, "recovery": ev.Recovery})
	if e != nil {
		return Review{}, e
	}
	return Review{identity, evidence, finger}, nil
}
func ConfigurationHash(key []byte, conf Object) (string, error) {
	if len(key) == 0 || len(conf) == 0 {
		return "", ErrEvidence
	}
	var value any
	if raw, ok := conf["helm_configuration"]; ok {
		h, ok := raw.(Object)
		if !ok {
			return "", ErrEvidence
		}
		if _, ok = h["schema"]; !ok {
			return "", ErrEvidence
		}
		v, ok := h["values"]
		if !ok {
			return "", ErrEvidence
		}
		value = Object{"helm_values_schema": h["schema"], "values": v, "chart_name": conf["chart_name"], "chart_version": conf["chart_version"]}
	} else {
		m := Object{}
		for k, v := range conf {
			if k != "revision" && k != "chart_digest" {
				m[k] = v
			}
		}
		value = declaration(m, "")
	}
	return ProtectedState(key, value)
}

// ProtectedState binds private deployment evidence, including unmasked file contents, without disclosing it.
func ProtectedState(key []byte, value any) (string, error) {
	if len(key) == 0 {
		return "", ErrEvidence
	}
	s, e := legacyjson.Compact(value)
	if e != nil {
		return "", ErrEvidence
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("deployment-state-v1:" + s))
	return hex.EncodeToString(mac.Sum(nil)), nil
}
func declaration(v any, key string) any {
	labels := strings.EqualFold(key, "labels") || strings.EqualFold(key, "annotations")
	if list, ok := v.([]any); ok {
		if labels {
			kv := Object{}
			for _, item := range list {
				s, ok := item.(string)
				k, val, cut := strings.Cut(s, "=")
				if !ok || !cut {
					kv = nil
					break
				}
				kv[k] = val
			}
			if kv != nil {
				return declaration(kv, key)
			}
		}
		out := make([]any, len(list))
		for i, x := range list {
			out[i] = declaration(x, "")
		}
		return out
	}
	if m, ok := v.(Object); ok {
		out := Object{}
		for k, x := range m {
			if labels && slices.Contains([]string{prefix + "managed-by", prefix + "target-id", prefix + "schema", prefix + "deployment-id"}, k) {
				continue
			}
			x = declaration(x, k)
			if strings.EqualFold(k, "labels") || strings.EqualFold(k, "annotations") || strings.EqualFold(k, "metadata") {
				if empty(x) {
					continue
				}
			}
			out[k] = x
		}
		return out
	}
	return v
}
func empty(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case bool:
		return !x
	case string:
		return x == ""
	case Object:
		return len(x) == 0
	case []any:
		return len(x) == 0
	}
	return false
}
