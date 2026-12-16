package sqlite

import (
	"context"
	"database/sql"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"reflect"
)

// Keep the release's target/binding order: version evidence is a list in the approval fingerprint.
func queueProofSubjects(p fields, single bool) (map[string][]deployplan.SSHProofSubject, error) {
	out := map[string][]deployplan.SSHProofSubject{}
	rank := 0
	targets, _ := p["targets"].([]any)
	bindings, _ := p["policy_bindings"].([]any)
	for _, v := range targets {
		s, _ := v.(fields)
		if single {
			if len(targets) != 1 || s == nil || s["source_id"] == nil || str(s["channel"]) == "" || len(bindings) != 0 {
				return nil, errNoManualTarget
			}
			out[""] = []deployplan.SSHProofSubject{{Rank: 0, Selected: s}}
			continue
		}
		for _, raw := range bindings {
			b, _ := raw.(fields)
			if s == nil || b == nil || !reflect.DeepEqual(b["tracker_source_id"], s["source_id"]) || !reflect.DeepEqual(b["channel_name"], s["channel"]) || !reflect.DeepEqual(b["deploy_alias"], s["deploy_alias"]) {
				continue
			}
			name := str(b["service"])
			if name == "" {
				return nil, errSSHOwner
			}
			out[name] = append(out[name], deployplan.SSHProofSubject{Rank: rank, Selected: s})
			rank++
		}
	}
	return out, nil
}

func (q *Queue) sshQueueBindings(ctx context.Context, tx *sql.Tx, executor, task int64) (deployplan.BoundServices, error) {
	return q.queueServiceBindings(ctx, tx, executor, task, "ssh")
}

// Resolve only persisted, currently authorized service bindings; a shared image never selects another service.
func (q *Queue) queueServiceBindings(ctx context.Context, tx *sql.Tx, executor, task int64, kind string) (deployplan.BoundServices, error) {
	return q.serviceBindings(ctx, tx, executor, task, kind, false)
}

func (q *Queue) serviceBindings(ctx context.Context, tx *sql.Tx, executor, task int64, kind string, inspection bool) (deployplan.BoundServices, error) {
	s, e := readExecutorSnapshot(ctx, tx, executor, true, true)
	if e != nil {
		return nil, e
	}
	return serviceBindingsFromSnapshot(ctx, tx, executor, task, kind, inspection, s)
}

func serviceBindingsFromSnapshot(ctx context.Context, tx *sql.Tx, executor, task int64, kind string, inspection bool, s deploymentSnapshot) (deployplan.BoundServices, error) {
	raw, scope, baseline, e := evidenceRequest(ctx, tx, executor, task, inspection)
	if e != nil {
		return nil, e
	}
	if s.Executor["deployment_environment_type"] != kind {
		return nil, errSSHOwner
	}
	p, e := materialJSON(&raw)
	if e != nil {
		return nil, e
	}
	if p["config_identity"] != s.Identity || !baseline && s.ResourceKey != scope {
		return nil, errPayloadChanged
	}
	if !baseline {
		if p["manual"] == true {
			e = verifyLegacyManual(ctx, tx, p, scope)
		} else {
			e = verifyAutomaticTargets(ctx, tx, p)
		}
		if e != nil {
			return nil, e
		}
	}
	bindings, e := executorBindings(ctx, tx, executor)
	if e != nil {
		return nil, e
	}
	single := objMode(s.Executor["target_ref"]) == "container" && (kind == "docker" || kind == "podman")
	subjects, e := queueProofSubjects(p, single)
	if e != nil {
		return nil, e
	}
	out := deployplan.BoundServices{}
	for _, b := range bindings {
		if baseline {
			group := subjects[b.service.String]
			if len(group) == 0 {
				continue
			}
			selected := group[0].Selected
			coordinate, _ := selected["target"].([]any)
			if !b.enabled || len(coordinate) != 2 || !sameBindingJSON(selected["source_id"], b.source) || selected["channel"] != b.channel {
				return nil, errPayloadChanged
			}
			b.target = fields{"deploy_alias": coordinate[0], "digest": coordinate[1]}
		}
		if b.target == nil {
			continue
		}
		if single == b.service.Valid || b.kind != "container" {
			return nil, errSSHOwner
		}
		var raw string
		if e = tx.QueryRowContext(ctx, `SELECT source_config FROM aggregate_tracker_sources WHERE id=?`, b.source).Scan(&raw); e != nil {
			return nil, e
		}
		cfg, e := materialJSON(&raw)
		if e != nil {
			return nil, e
		}
		name := b.service.String
		out[name] = deployplan.ServiceCoordinate{SourceImage: str(cfg["image"]), Registry: str(cfg["registry"]), Tag: str(b.target["deploy_alias"]), Digest: str(b.target["digest"]), Selection: str(s.Executor["image_selection_mode"]), Reference: str(s.Executor["image_reference_mode"])}
		if group := subjects[name]; len(group) > 0 {
			var channel fields
			channels, _ := cfg["release_channels"].([]any)
			if e := normalizeSourceChannels(channels); e != nil {
				return nil, e
			}
			for _, item := range channels {
				row := item.(fields)
				if row["name"] == b.channel {
					if channel != nil {
						return nil, errSSHOwner
					}
					channel = row
				}
			}
			if channel != nil {
				for i := range group {
					group[i].Channel = channel
				}
				v := out[name]
				v.Proofs = group
				out[name] = v
			}
		}
	}
	if len(out) == 0 {
		return nil, errNoManualTarget
	}
	return out, nil
}
