package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
)

type FetchRequest struct {
	Tracker, Mode         string
	SourceIDs, RequestIDs []int64
	PriorityAliases       []string
	TriggerKey            *string
	InitialAttempts       int
	MaxRetries            *int
}

var errFetchDisabled = errors.New("Tracker is disabled")
var errFetchSources = errors.New("Tracker source is missing or disabled")

func (q *Queue) EnqueueFetch(ctx context.Context, r FetchRequest, now time.Time) (int64, error) {
	return q.enqueue(ctx, now, func(tx *sql.Tx) (EnqueueRequest, error) { return buildFetch(ctx, tx, r) })
}

func buildFetch(ctx context.Context, tx *sql.Tx, r FetchRequest) (EnqueueRequest, error) {
	var in EnqueueRequest
	if r.Mode != "manual" && r.Mode != "scheduled" && r.Mode != "webhook" {
		return in, errors.New("invalid fetch trigger")
	}
	id, ids, hash, err := fetchScope(ctx, tx, r.Tracker, r.SourceIDs)
	if errors.Is(err, sql.ErrNoRows) {
		return in, errors.New("Tracker not found")
	}
	if err != nil {
		return in, err
	}
	requests := append([]int64{}, r.RequestIDs...)
	slices.Sort(requests)
	aliases := append([]string{}, r.PriorityAliases...)
	body, err := json.Marshal(fields{"tracker_id": id, "tracker_name": r.Tracker, "source_ids": ids, "config_identity": hash, "trigger_mode": r.Mode, "request_ids": requests, "priority_aliases": aliases})
	if err != nil {
		return in, err
	}
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return EnqueueRequest{Kind: "fetch", ResourceKey: fmt.Sprintf("tracker:%d", id), DedupeKey: fmt.Sprintf("fetch:%d:%s", id, strings.Join(parts, ",")), Label: r.Tracker, TriggerMode: r.Mode, Payload: body, JoinRunning: r.Mode == "manual", TriggerKey: r.TriggerKey, InitialAttempts: r.InitialAttempts, MaxRetries: r.MaxRetries}, nil
}

// source_ids are sorted for the resource key; models retain their released (rank,id) order in the hash.
func fetchScope(ctx context.Context, tx *sql.Tx, name string, want []int64) (int64, []int64, string, error) {
	var id int64
	var enabled bool
	var primary, desc *string
	var policy, rawNotes string
	err := tx.QueryRowContext(ctx, `SELECT a.id,a.enabled,a.changelog_policy,s.source_key,a.description,a.release_notes_config FROM aggregate_trackers a LEFT JOIN aggregate_tracker_sources s ON a.primary_changelog_source_id=s.id AND s.aggregate_tracker_id=a.id WHERE a.name=?`, name).Scan(&id, &enabled, &policy, &primary, &desc, &rawNotes)
	if err != nil {
		return 0, nil, "", err
	}
	if !enabled {
		return 0, nil, "", errFetchDisabled
	}
	notes := fields{"source": "release_notes", "changelog_source_key": nil, "path_template": "CHANGELOG.md", "ref_strategy": "default_branch", "ref": nil, "extraction_mode": "version_section", "version_heading_template": nil, "subheading_prefix": nil}
	if err = json.Unmarshal([]byte(rawNotes), &notes); err != nil {
		return 0, nil, "", err
	}
	tracker := fields{"id": id, "name": name, "enabled": true, "description": stringValueOrNil(desc), "changelog_policy": policy, "primary_changelog_source_key": stringValueOrNil(primary), "release_notes": notes}
	rows, err := tx.QueryContext(ctx, `SELECT id,source_rank,source_key,source_type,enabled,credential_name,source_config FROM aggregate_tracker_sources WHERE aggregate_tracker_id=? ORDER BY source_rank,id`, id)
	if err != nil {
		return 0, nil, "", err
	}
	defer rows.Close()
	var selected []any
	var ids []int64
	var main fields
	for rows.Next() {
		var sid, rank int64
		var key, kind, raw string
		var active bool
		var cred *string
		if err = rows.Scan(&sid, &rank, &key, &kind, &active, &cred, &raw); err != nil {
			return 0, nil, "", err
		}
		model, e := sourceModel(sid, id, rank, key, kind, active, cred, raw)
		if e != nil {
			return 0, nil, "", e
		}
		if main == nil && active || primary != nil && key == *primary {
			main = model
		}
		if active && (want == nil || slices.Contains(want, sid)) {
			ids = append(ids, sid)
			selected = append(selected, model)
		}
	}
	if err = rows.Err(); err != nil {
		return 0, nil, "", err
	}
	rows.Close()
	slices.Sort(ids)
	if len(ids) == 0 {
		return 0, nil, "", errFetchSources
	}
	if want != nil {
		unique := slices.Clone(want)
		slices.Sort(unique)
		if !slices.Equal(slices.Compact(unique), ids) {
			return 0, nil, "", errFetchSources
		}
	}
	cfg, err := fetchRuntimeConfig(ctx, tx, name, main)
	if err != nil {
		return 0, nil, "", err
	}
	hash, err := selection.Hash(fields{"tracker": tracker, "sources": selected, "config": cfg})
	return id, ids, hash, err
}

type fetchPayload struct {
	ID       int64    `json:"tracker_id"`
	Name     string   `json:"tracker_name"`
	Sources  []int64  `json:"source_ids"`
	Hash     string   `json:"config_identity"`
	Mode     string   `json:"trigger_mode"`
	Requests []int64  `json:"request_ids"`
	Priority []string `json:"priority_aliases"`
}

func decodeFetch(payload []byte) (fetchPayload, error) {
	var p fetchPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return p, err
	}
	if p.ID <= 0 || p.Name == "" || len(p.Sources) == 0 || len(p.Hash) != 64 || (p.Mode != "manual" && p.Mode != "webhook" && p.Mode != "scheduled") {
		return p, errors.New("invalid fetch scope")
	}
	return p, nil
}

func (p fetchPayload) current(ctx context.Context, tx *sql.Tx) (bool, error) {
	id, _, hash, err := fetchScope(ctx, tx, p.Name, p.Sources)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, errFetchDisabled) || errors.Is(err, errFetchSources) {
		return false, nil
	}
	return err == nil && p.ID == id && p.Hash == hash, err
}
func stringValueOrNil(p *string) any {
	if p != nil {
		return *p
	}
	return nil
}

func fetchRuntimeConfig(ctx context.Context, tx *sql.Tx, name string, source fields) (fields, error) {
	cfg := source["source_config"].(fields)
	out := pick(cfg, "repo project instance chart image registry")
	out["name"], out["type"], out["enabled"], out["credential_name"] = name, source["source_type"], true, source["credential_name"]
	out["version_format"] = firstValue(cfg["version_format"], "dotted")
	channels := []any{}
	for _, c := range source["release_channels"].([]any) {
		channels = append(channels, pick(c.(fields), "name type include_pattern exclude_pattern enabled"))
	}
	out["channels"] = channels
	interval, limit, timeout := 360, 10, 15
	fallback := false
	sortMode, mode := "semver", "rest_first"
	err := tx.QueryRowContext(ctx, `SELECT coalesce(interval,60),coalesce(fetch_limit,10),coalesce(fetch_timeout,15),coalesce(fallback_tags,0),coalesce(nullif(version_sort_mode,''),'published_at'),coalesce(nullif(github_fetch_mode,''),'rest_first') FROM trackers WHERE name=? AND repo IS NULL AND project IS NULL AND instance IS NULL AND chart IS NULL AND image IS NULL AND registry IS NULL`, name).Scan(&interval, &limit, &timeout, &fallback, &sortMode, &mode)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if sortMode == "published_at" {
		sortMode = "semver"
	}
	out["interval"], out["fetch_limit"], out["fetch_timeout"], out["fallback_tags"], out["version_sort_mode"], out["github_fetch_mode"] = interval, limit, timeout, fallback, sortMode, mode
	return out, nil
}
