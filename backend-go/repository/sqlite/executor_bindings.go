package sqlite

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/legacyjson"
)

var imageSHA256 = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

type executorBinding struct {
	service                sql.NullString
	tracker, kind, channel string
	source                 int64
	enabled                bool
	target                 fields
}

// Read all configured bindings even when only one tracker was checked. No enqueue or write.
func executorBindings(ctx context.Context, tx *sql.Tx, executor int64) ([]executorBinding, error) {
	var mode string
	var single sql.NullInt64
	var channel sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT json_extract(target_ref,'$.mode'),tracker_source_id,channel_name FROM executors WHERE id=?`, executor).Scan(&mode, &single, &channel); err != nil {
		return nil, err
	}
	var rows *sql.Rows
	var err error
	switch mode {
	case "portainer_stack", "docker_compose", "kubernetes_workload", "ssh_compose":
		rows, err = tx.QueryContext(ctx, `SELECT b.service,a.name,s.source_type,b.channel_name,s.id,a.enabled AND s.enabled FROM executor_service_bindings b LEFT JOIN aggregate_tracker_sources s ON s.id=b.tracker_source_id LEFT JOIN aggregate_trackers a ON a.id=s.aggregate_tracker_id WHERE b.executor_id=? ORDER BY b.service`, executor)
	case "container", "helm_release":
		if !single.Valid || !channel.Valid {
			return nil, errors.New("legacy_executor_binding_unresolved")
		}
		rows, err = tx.QueryContext(ctx, `SELECT NULL,a.name,s.source_type,?,s.id,a.enabled AND s.enabled FROM aggregate_tracker_sources s JOIN aggregate_trackers a ON a.id=s.aggregate_tracker_id WHERE s.id=?`, channel.String, single.Int64)
	default:
		return nil, errors.New("unknown_executor_target_mode")
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []executorBinding
	for rows.Next() {
		var b executorBinding
		if err = rows.Scan(&b.service, &b.tracker, &b.kind, &b.channel, &b.source, &b.enabled); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, errors.New("missing_executor_bindings")
	}
	requiredKind := "container"
	if mode == "helm_release" {
		requiredKind = "helm"
	}
	for i := range out {
		b := &out[i]
		if !b.enabled {
			continue
		}
		if b.kind != requiredKind {
			return nil, errors.New("invalid_executor_source_type")
		}
		p, handled, err := boundSelection(ctx, tx, b.source, b.channel)
		if err != nil {
			return nil, err
		}
		if !handled {
			// A new source with no evidence cannot borrow another source's aggregate image.
			var history bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM source_release_history WHERE tracker_source_id=?) OR EXISTS(SELECT 1 FROM source_release_observations WHERE tracker_source_id=?)`, b.source, b.source).Scan(&history); err != nil {
				return nil, err
			}
			if !history {
				continue
			}
			return nil, errInventoryBackfill
		}
		if p != nil {
			b.target, err = b.selectedTarget(p)
			if err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func (b executorBinding) selectedTarget(p fields) (fields, error) {
	alias := str(p["tag_name"])
	raw := firstValue(p["artifact_digest"], p["commit_sha"])
	digest := strings.ToLower(strings.TrimSpace(str(raw)))
	identity := alias + "@no_digest"
	var image, service, chart, chartDigest any
	if imageSHA256.MatchString(digest) {
		image = digest
		identity = "artifact@" + digest
	}
	if b.service.Valid {
		service = b.service.String
	}
	if b.kind == "helm" {
		chart = firstValue(p["chart_version"], alias)
		chartDigest = raw
	}
	aliases, err := strList(p["aliases"])
	if err != nil {
		return nil, err
	}
	return fields{
		"service": service, "tracker_name": b.tracker, "tracker_source_id": b.source, "channel_name": b.channel,
		"version": alias, "display_version": firstValue(p["logical_version"], p["version"]),
		"deploy_alias": alias, "aliases": aliases, "digest": image,
		"chart_version": chart, "chart_digest": chartDigest, "identity_key": identity, "selection_revision": p["selection_revision"],
	}, nil
}

// This is the released vector of resolvable coordinates, not authorization to enqueue it.
func bindingVector(bindings []executorBinding) ([]fields, string, error) {
	var targets []fields
	bindings = slices.Clone(bindings)
	slices.SortFunc(bindings, func(a, b executorBinding) int {
		return cmp.Or(cmp.Compare(a.tracker, b.tracker), cmp.Compare(a.service.String, b.service.String),
			cmp.Compare(a.source, b.source), cmp.Compare(a.channel, b.channel))
	})
	for _, b := range bindings {
		if b.target != nil {
			targets = append(targets, b.target)
		}
	}
	if len(targets) == 0 {
		return nil, "", nil
	}
	coordinates := make([]any, len(targets))
	for i, t := range targets {
		coordinates[i] = pick(t, bindingCoordinates)
	}
	encoded, err := legacyjson.Sorted(coordinates, false)
	if err != nil {
		return nil, "", err
	}
	var compact bytes.Buffer
	if err = json.Compact(&compact, []byte(encoded)); err != nil {
		return nil, "", err
	}
	return targets, fmt.Sprintf("%s:bindings:%x", targets[0]["tracker_name"], sha256.Sum256(compact.Bytes())), nil
}
