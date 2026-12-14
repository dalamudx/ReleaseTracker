package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/task"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/notifications"
	"maps"
	"slices"
	"time"
)

type fetchEvidence struct {
	sources    string
	projection map[string]bool
}
type fetchCheck struct {
	claim   Claim
	before  fetchEvidence
	ordered []int64
}
type sourceFailure struct {
	source   int64
	code     string
	retry    bool
	after    time.Duration
	key      string
	upstream *discovery.UpstreamError
}

// Compare the released tokens, not run/observation timestamps or regenerated projection row IDs.
func readFetchEvidence(ctx context.Context, tx *sql.Tx, p fetchPayload) (fetchEvidence, error) {
	out := fetchEvidence{projection: map[string]bool{}}
	ids, err := json.Marshal(p.Sources)
	if err != nil {
		return out, err
	}
	err = tx.QueryRowContext(ctx, `WITH checked(id) AS (SELECT value FROM json_each(?)),ranked AS (
 SELECT a.tracker_source_id AS source,a.normalized_alias AS alias,a.source_release_history_id AS h,coalesce(s.digest,'') AS digest,row_number() OVER (PARTITION BY a.tracker_source_id,a.normalized_alias ORDER BY a.last_observed_at DESC,a.id DESC) AS n FROM source_release_aliases a JOIN source_release_history s ON s.id=a.source_release_history_id WHERE a.tracker_source_id IN checked),
 tokens AS (SELECT id,coalesce((SELECT max(id) FROM source_release_history WHERE tracker_source_id=c.id),0) AS latest FROM checked c)
 SELECT json_array((SELECT json_group_array(json_array(id,latest) ORDER BY id) FROM tokens),(SELECT json_group_array(json_array(source,alias,h,digest) ORDER BY source,alias) FROM ranked WHERE n=1))`, string(ids)).Scan(&out.sources)
	if err != nil {
		return out, err
	}
	add := func(version, tag string, channel, commit, digest *string) error {
		raw, e := json.Marshal([5]any{version, tag, channel, commit, digest})
		if e == nil {
			out.projection[string(raw)] = true
		}
		return e
	}
	rows, err := loadSelections(ctx, p.ID, tx.QueryContext)
	if err != nil {
		return out, err
	}
	if len(rows) != 0 {
		selected, e := displayWinners(rows)
		if e != nil {
			return out, e
		}
		for _, c := range selected {
			if e = add(c.Version, c.Tag, c.Channel, c.Commit, c.Digest); e != nil {
				return out, e
			}
		}
		return out, nil
	}
	legacy, e := tx.QueryContext(ctx, `SELECT c.version,c.tag_name,json_extract(h.raw_payload,'$.channel_name'),h.commit_sha,c.digest FROM tracker_current_releases c JOIN tracker_release_history t ON t.id=c.tracker_release_history_id JOIN source_release_history h ON h.id=t.primary_source_release_history_id WHERE c.aggregate_tracker_id=? AND NOT EXISTS(SELECT 1 FROM source_inventory_scans i JOIN aggregate_tracker_sources s ON s.id=i.tracker_source_id WHERE s.aggregate_tracker_id=c.aggregate_tracker_id)`, p.ID)
	if e != nil {
		return out, e
	}
	defer legacy.Close()
	for legacy.Next() {
		var v, tag string
		var ch, commit, digest *string
		if e = legacy.Scan(&v, &tag, &ch, &commit, &digest); e != nil {
			return out, e
		}
		if e = add(v, tag, ch, commit, digest); e != nil {
			return out, e
		}
	}
	return out, legacy.Err()
}
func (q *Queue) beginFetchCheck(ctx context.Context, c Claim) (fetchCheck, error) {
	check := fetchCheck{claim: c}
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		now := q.now()
		p, e := ownedFetch(ctx, tx, c, now)
		if e != nil {
			return e
		}
		if e = q.checkFetchCommit(ctx, tx, c); e != nil {
			return e
		}
		raw, e := json.Marshal(p.Sources)
		if e != nil {
			return e
		}
		rows, e := tx.QueryContext(ctx, `SELECT id FROM aggregate_tracker_sources WHERE aggregate_tracker_id=? AND id IN (SELECT value FROM json_each(?)) ORDER BY source_rank,id`, p.ID, string(raw))
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if e = rows.Scan(&id); e != nil {
				return e
			}
			check.ordered = append(check.ordered, id)
		}
		if e = rows.Err(); e != nil {
			return e
		}
		rows.Close()
		check.before, e = readFetchEvidence(ctx, tx, p)
		return e
	})
	return check, e
}

// Status and the result handed to the worker describe the same committed projection. A late failure rolls both back.
func (q *Queue) completeFetchCheck(ctx context.Context, check fetchCheck, runs []sourceRun, failures []sourceFailure, warnings bool) (task.FetchOutcome, error) {
	var out task.FetchOutcome
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		c := check.claim
		now := q.now()
		p, e := ownedFetch(ctx, tx, c, now)
		if e != nil {
			return e
		}
		if check.before.projection == nil {
			return errors.New("missing_fetch_baseline")
		}
		var previous projection
		var subscribers []notifications.Notifier
		if len(failures) == 0 {
			subscribers, e = listNotifiers(ctx, tx.QueryContext)
			if e != nil {
				return e
			}
			if len(subscribers) > 0 {
				previous, e = (projectionReader{tx}).projection(ctx, p.Name)
				if e != nil {
					return e
				}
			}
		}
		ids, published, e := publishFetchTx(ctx, tx, c, p, runs, now)
		if e != nil {
			return e
		}
		if published != (len(failures) == 0) {
			return errors.New("invalid_fetch_failure_set")
		}
		after, e := readFetchEvidence(ctx, tx, p)
		if e != nil {
			return e
		}
		out.End.State = "no_change"
		if after.sources != check.before.sources || !maps.Equal(after.projection, check.before.projection) {
			out.End.State = "succeeded"
		}
		view, e := (projectionReader{tx}).projection(ctx, p.Name)
		if e != nil {
			return e
		}
		gs := view.legacy
		if gs == nil {
			gs = groups(view.obs)
		}
		best, e := view.winner(gs)
		if e != nil {
			return e
		}
		var latest any
		if best != nil {
			latest = best.summary["version"]
		}
		if published && len(subscribers) > 0 {
			if e := enqueueReleaseChanges(ctx, tx, subscribers, p.Name, previous, view.obs, best, epoch(now)); e != nil {
				return e
			}
		}
		result := fields{"source_fetch_run_ids": ids, "latest_version": latest, "warnings": warnings && published}
		if !published {
			out.End.State = "failed"
			out.Retryable = true
			code := failures[0].code
			seen := map[int64]bool{}
			var detail []fields
			for _, f := range failures {
				if f.code == "" || f.after < 0 || seen[f.source] || !slices.ContainsFunc(runs, func(r sourceRun) bool { return r.source == f.source && r.history == nil }) {
					return errors.New("invalid_fetch_failure")
				}
				seen[f.source] = true
				if out.Retryable && !f.retry {
					code = f.code
					out.Retryable = false
				}
				out.RetryAfter = max(out.RetryAfter, f.after)
				detail = append(detail, fields{"state": "failed", "code": f.code, "message": nil, "result": fields{}, "retryable": f.retry, "retry_after": f.after.Seconds(), "source_id": f.source, "source_key": f.key, "upstream": f.upstream})
			}
			for _, r := range runs {
				if r.history == nil && !seen[r.source] {
					return errors.New("missing_fetch_failure")
				}
			}
			result["source_failures"] = detail
			out.End.Code = &code
		}
		out.End.Result, e = json.Marshal(result)
		if e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, `INSERT OR REPLACE INTO tracker_status(name,type,enabled,last_check,last_version,error) SELECT ?,source_type,1,?,?,? FROM aggregate_tracker_sources WHERE id=? AND aggregate_tracker_id=?`, p.Name, fetchStamp(now), latest, out.End.Code, view.runtimeSource, p.ID)
		if e != nil {
			return e
		}
		return q.checkFetchCommit(ctx, tx, c)
	})
	if err != nil {
		return task.FetchOutcome{}, err
	}
	return out, nil
}
