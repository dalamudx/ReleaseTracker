package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/legacyjson"
)

const bindingCoordinates = "service tracker_name tracker_source_id channel_name deploy_alias identity_key chart_version chart_digest"
const selectionRulesVersion = 7 // 1.1.19 selection contract
var errStaleDesired = errors.New("stale_executor_desired_target")

// Use the released compact, sorted ASCII JSON as both payload and fingerprint.
func desiredJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	var value any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err = d.Decode(&value); err != nil {
		return "", err
	}
	spaced, err := legacyjson.Sorted(value, true)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	err = json.Compact(&buf, []byte(spaced))
	return buf.String(), err
}

func desiredCoordinates(targets []fields) ([]string, error) {
	keys := make([]string, len(targets))
	for i, t := range targets {
		k, err := desiredJSON(pick(t, bindingCoordinates))
		if err != nil {
			return nil, err
		}
		keys[i] = k
	}
	slices.Sort(keys)
	return keys, nil
}

// Only explicitly bound executors of this tracker participate. Always resolve all of each executor's bindings.
func publishBoundExecutors(ctx context.Context, tx *sql.Tx, parent int64, stamp string) error {
	rows, err := tx.QueryContext(ctx, `WITH sources AS (SELECT id FROM aggregate_tracker_sources WHERE aggregate_tracker_id=? AND enabled)
 SELECT id FROM executors WHERE enabled AND update_mode!='manual' AND (tracker_source_id IN sources OR id IN (SELECT executor_id FROM executor_service_bindings WHERE tracker_source_id IN sources)) ORDER BY id`, parent)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if err = rows.Close(); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err = publishExecutorDesired(ctx, tx, id, "", stamp); err != nil {
			return err
		}
	}
	return nil
}

// Task IDs are durable, monotonic boundaries even when several publications share a timestamp.
func lastDesiredTask(ctx context.Context, tx *sql.Tx, executor int64, revision string) (int64, error) {
	var id int64
	e := tx.QueryRowContext(ctx, `SELECT coalesce(max(id),0) FROM tasks WHERE kind='deploy' AND dedupe_key=? AND json_extract(payload,'$.executor_id')=? AND json_type(payload,'$.manual')='false' AND json_extract(payload,'$.desired_revision')=?`, "deploy:"+strconv.FormatInt(executor, 10), executor, revision).Scan(&id)
	return id, e
}

// Call only after a complete relevant check or explicit startup reconciliation.
// No task is dispatched here. Empty selections cannot authorize old pending work.
func publishExecutorDesired(ctx context.Context, tx *sql.Tx, executor int64, tracker, stamp string) (bool, error) {
	var auto bool
	if err := tx.QueryRowContext(ctx, `SELECT enabled AND update_mode!='manual' FROM executors WHERE id=?`, executor).Scan(&auto); err != nil || !auto {
		return false, err
	}
	bindings, err := executorBindings(ctx, tx, executor)
	if err != nil {
		return false, err
	}
	if tracker != "" && !slices.ContainsFunc(bindings, func(b executorBinding) bool { return b.enabled && b.tracker == tracker }) {
		return false, nil
	}
	targets, revision, err := bindingVector(bindings)
	if err != nil || len(targets) == 0 {
		return false, err
	}
	name := str(targets[0]["tracker_name"])
	identity := strings.TrimPrefix(revision, name+":")
	var oldRevision, raw string
	old := fields{}
	err = tx.QueryRowContext(ctx, `SELECT desired_state_revision,desired_target FROM executor_desired_state WHERE executor_id=?`, executor).Scan(&oldRevision, &raw)
	if err == nil {
		d := json.NewDecoder(strings.NewReader(raw))
		d.UseNumber()
		if err = d.Decode(&old); err != nil {
			return false, err
		}
		if old == nil {
			return false, errors.New("invalid_executor_desired_target")
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	rebase := oldRevision == revision
	if !rebase && old["tracker_name"] == name {
		prev, ok := old["binding_targets"].([]any)
		if ok && len(prev) == len(targets) {
			prior := make([]fields, len(prev))
			for i, v := range prev {
				prior[i], _ = v.(map[string]any)
			}
			a, e := desiredCoordinates(prior)
			if e != nil {
				return false, e
			}
			b, e := desiredCoordinates(targets)
			if e != nil {
				return false, e
			}
			rebase = slices.Equal(a, b)
		}
	}
	desired := old
	if !rebase {
		desired = fields{"tracker_name": name, "previous_version": old["current_version"], "current_version": targets[0]["display_version"], "previous_identity_key": old["current_identity_key"]}
		if oldRevision != "" {
			after, e := lastDesiredTask(ctx, tx, executor, revision)
			if e != nil {
				return false, e
			}
			if after > 0 {
				desired["desired_after_task_id"] = after
			}
		}
	}
	desired["selection_revision"] = selectionRulesVersion
	desired["current_identity_key"] = identity
	desired["binding_targets"] = targets
	payload, err := desiredJSON(desired)
	if err != nil {
		return false, err
	}
	if rebase {
		if oldRevision != revision || raw != payload {
			_, err = tx.ExecContext(ctx, `UPDATE executor_desired_state SET desired_state_revision=?,desired_target=?,desired_target_fingerprint=?,last_completed_revision=CASE WHEN last_completed_revision=? THEN ? ELSE last_completed_revision END,updated_at=? WHERE executor_id=?`, revision, payload, payload, oldRevision, revision, stamp, executor)
		}
		return false, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO executor_desired_state(executor_id,desired_state_revision,desired_target,desired_target_fingerprint,pending,created_at,updated_at) VALUES(?,?,?,?,1,?,?) ON CONFLICT(executor_id) DO UPDATE SET desired_state_revision=excluded.desired_state_revision,desired_target=excluded.desired_target,desired_target_fingerprint=excluded.desired_target_fingerprint,pending=1,next_eligible_at=NULL,claimed_by=NULL,claimed_at=NULL,claim_until=NULL,updated_at=excluded.updated_at`, executor, revision, payload, payload, stamp, stamp)
	return err == nil, err
}

// This fences queue admission, not adapter writes: a worker must recheck before mutation.
func verifyAutomaticTargets(ctx context.Context, tx *sql.Tx, p fields) error {
	id, ok := p["executor_id"].(json.Number)
	if !ok {
		return errStaleDesired
	}
	executor, err := id.Int64()
	if err != nil || executor <= 0 {
		return errStaleDesired
	}
	if manual, ok := p["manual"].(bool); !ok || manual || p["selection_revision"] != json.Number(strconv.Itoa(selectionRulesVersion)) {
		return errStaleDesired
	}
	v, e := automaticTargets(ctx, tx, executor, str(p["desired_revision"]))
	if e != nil {
		return e
	}
	marker, present := p["desired_after_task_id"]
	if v.backfill || present != (v.after > 0) || present && marker != json.Number(strconv.FormatInt(v.after, 10)) {
		return errStaleDesired
	}
	if v.policy != str(p["auto_update_policy"]) || !sameBindingJSON(p["targets"], v.targets) || !sameBindingJSON(p["policy_bindings"], v.bindings) {
		return errStaleDesired
	}
	return nil
}

type automaticTargetSet struct {
	label, policy     string
	after             int64
	backfill          bool
	targets, bindings []fields
}

// Read both the published revision and current source evidence; a stale stored vector cannot authorize a new request.
func automaticTargets(ctx context.Context, tx *sql.Tx, executor int64, expected string) (automaticTargetSet, error) {
	var out automaticTargetSet
	var revision, stored, policy string
	var completed sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT d.desired_state_revision,d.desired_target,e.auto_update_policy,e.name,d.last_completed_revision FROM executor_desired_state d JOIN executors e ON e.id=d.executor_id WHERE d.executor_id=? AND d.pending AND e.enabled AND e.update_mode!='manual'`, executor).Scan(&revision, &stored, &policy, &out.label, &completed)
	if errors.Is(err, sql.ErrNoRows) {
		return out, errStaleDesired
	}
	if err != nil {
		return out, err
	}
	if revision != expected {
		return out, errStaleDesired
	}
	bindings, err := executorBindings(ctx, tx, executor)
	if err != nil {
		return out, err
	}
	targets, fresh, err := bindingVector(bindings)
	if err != nil {
		return out, err
	}
	if fresh == "" || revision != fresh {
		return out, errStaleDesired
	}
	var desired struct {
		Rules   int      `json:"selection_revision"`
		Targets []fields `json:"binding_targets"`
		After   *int64   `json:"desired_after_task_id"`
	}
	d := json.NewDecoder(strings.NewReader(stored))
	d.UseNumber()
	if err = d.Decode(&desired); err != nil {
		return out, err
	}
	if desired.Rules != selectionRulesVersion || len(targets) != len(desired.Targets) {
		return out, errStaleDesired
	}
	if desired.After != nil {
		out.after = *desired.After
		if out.after < 0 {
			return out, errStaleDesired
		}
	}
	// A 1.1.19 pending row has no occurrence marker. Separate its old receipt from intervening work.
	prior, e := lastDesiredTask(ctx, tx, executor, revision)
	if e != nil {
		return out, e
	}
	legacyReturn := desired.After == nil && completed.Valid && completed.String == revision
	// If old receipts were pruned, record zero once before the first new task is inserted.
	out.backfill = prior == 0 && legacyReturn
	if prior > out.after {
		var intervening bool
		e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks
 WHERE id>? AND kind IN ('deploy','recover') AND json_extract(payload,'$.executor_id')=?
 AND (kind='recover' OR json_extract(payload,'$.desired_revision') IS NOT ?)
 AND ((kind='deploy' AND json_type(payload,'$.manual')='false' AND json_type(payload,'$.desired_revision')='text')
      OR state IN ('succeeded','no_change') OR coalesce(json_extract(result,'$.mutation_started'),attempts>0)=1))`, prior, executor, revision).Scan(&intervening)
		if e != nil {
			return out, e
		}
		if intervening || legacyReturn {
			out.after = prior
			out.backfill = true
		}
	}
	policyBindings := []fields{}
	for _, b := range bindings {
		if b.service.Valid {
			policyBindings = append(policyBindings, fields{"service": b.service.String, "tracker_source_id": b.source, "channel_name": b.channel})
		}
	}
	queueTargets := make([]fields, len(targets))
	for i, t := range targets {
		queueTargets[i] = queueBindingTarget(t)
		if !sameBindingJSON(pick(desired.Targets[i], bindingCoordinates+" selection_revision digest"), pick(t, bindingCoordinates+" selection_revision digest")) {
			return out, errStaleDesired
		}
	}
	out.policy, out.bindings, out.targets = policy, policyBindings, queueTargets
	return out, nil
}

func queueBindingTarget(t fields) fields {
	v := pick(t, "tracker_name chart_version chart_digest")
	v["channel"] = t["channel_name"]
	v["source_id"] = t["tracker_source_id"]
	v["target"] = []any{t["deploy_alias"], t["digest"]}
	if r := str(t["selection_revision"]); r != "" {
		v["selection_revision"] = r
	}
	return v
}
func sameBindingJSON(a, b any) bool {
	x, e := json.Marshal(a)
	if e != nil {
		return false
	}
	y, e := json.Marshal(b)
	return e == nil && bytes.Equal(x, y)
}
