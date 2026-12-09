package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/legacyjson"
	"github.com/fernet/fernet-go"
)

// Queue is a writer for an existing, paired instance. The read-only service never constructs it.
type Queue struct {
	db           *sql.DB
	now          func() time.Time
	dbPath       string
	secretsPath  string
	keyMu        sync.RWMutex
	rotMu        sync.Mutex
	key          *fernet.Key
	encKeyStr    string
	fallbackKeys []*fernet.Key
	jwtSecret    string
}

func OpenQueue(ctx context.Context, dir string) (*Queue, error) {
	path := filepath.Join(dir, "releases.db")
	for _, p := range []string{path, filepath.Join(dir, "system-secrets.json")} {
		st, e := os.Lstat(p)
		if e != nil || !st.Mode().IsRegular() {
			return nil, errFiles
		}
	}
	secretsPath := filepath.Join(dir, "system-secrets.json")
	key, encStr, jwt, err := readKeyMaterial(secretsPath)
	if err != nil {
		return nil, err
	}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "mode=rw&_txlock=immediate&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"}
	db, e := sql.Open("sqlite", uri.String())
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	if e = checkBaseline(ctx, db); e == nil {
		e = checkPairMode(ctx, db, key, false)
	}
	if e != nil {
		db.Close()
		return nil, e
	}
	return &Queue{db: db, now: time.Now, dbPath: path, secretsPath: secretsPath, key: key, encKeyStr: encStr, jwtSecret: jwt}, nil
}
func (q *Queue) Close() error { return q.db.Close() }
func (q *Queue) transaction(ctx context.Context, do func(*sql.Tx) error) error {
	tx, e := q.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = do(tx); e != nil {
		return e
	}
	return tx.Commit()
}
func epoch(t time.Time) float64 { return float64(t.Unix()) + float64(t.Nanosecond())/1e9 }

type EnqueueRequest struct {
	Kind, ResourceKey, DedupeKey, Label, TriggerMode string
	TriggerKey                                       *string
	Payload                                          json.RawMessage
	MaxRetries                                       *int
	InitialAttempts                                  int
	DueAt                                            *time.Time
	JoinRunning, SupersedePending                    bool
}

// Enqueue compares Python's exact sorted payload bytes, not just the business dedupe key.
func (q *Queue) Enqueue(ctx context.Context, in EnqueueRequest, now time.Time) (int64, error) {
	return q.enqueue(ctx, now, func(*sql.Tx) (EnqueueRequest, error) { return in, nil })
}

// Build and insert in the same write transaction: a config edit cannot split selection from enqueue.
func (q *Queue) enqueue(ctx context.Context, now time.Time, build func(*sql.Tx) (EnqueueRequest, error)) (int64, error) {
	var id int64
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		in, e := build(tx)
		if e != nil {
			return e
		}
		id, e = enqueueTx(ctx, tx, in, now)
		return e
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

func enqueueTx(ctx context.Context, tx *sql.Tx, in EnqueueRequest, now time.Time) (int64, error) {
	var id int64
	if (in.Kind != "fetch" && in.Kind != "deploy" && in.Kind != "recover") || in.TriggerMode == "" || in.DedupeKey == "" || in.ResourceKey == "" || !json.Valid(in.Payload) {
		return 0, errors.New("invalid task")
	}
	var fields map[string]any
	dec := json.NewDecoder(strings.NewReader(string(in.Payload)))
	dec.UseNumber()
	if e := dec.Decode(&fields); e != nil || fields == nil {
		return 0, errors.New("invalid task payload")
	}
	payload, e := legacyjson.Sorted(fields, true)
	if e != nil {
		return 0, e
	}
	stamp := epoch(now)
	due := stamp
	if in.DueAt != nil {
		due = epoch(*in.DueAt)
	}
	automaticDeploy := in.Kind == "deploy" && in.TriggerMode == "automatic"
	if in.Kind == "deploy" && !automaticDeploy {
		if in.TriggerMode != "manual" {
			return 0, errors.New("invalid deployment trigger")
		}
		if err := verifyLegacyManual(ctx, tx, fields, in.ResourceKey); err != nil {
			return 0, err
		}
	}
	if automaticDeploy {
		if err := verifyAutomaticTargets(ctx, tx, fields); err != nil {
			return 0, err
		}
	}
	if in.TriggerKey != nil && *in.TriggerKey != "" {
		var state string
		var samePayload bool
		// A committed write appends a private baseline; it is not part of the automatic request.
		e := tx.QueryRowContext(ctx, `SELECT t.id,t.state, t.payload=? OR (
  ? AND g.trigger_mode='automatic' AND t.kind='deploy'
  AND json_type(t.result,'$.mutation_started') IS 'true' AND json_type(t.payload,'$.readiness_baseline') IS 'object'
  AND json_remove(t.payload,'$.readiness_baseline')=json(?)
) FROM tasks t JOIN task_triggers g ON g.task_id=t.id WHERE g.trigger_key=?`, payload, automaticDeploy, payload, *in.TriggerKey).Scan(&id, &state, &samePayload)
		switch {
		case e == nil && state != "superseded":
			if in.Kind == "deploy" && !samePayload {
				return 0, errStaleDesired
			}
			if in.SupersedePending && (state == "queued" || state == "retry_wait" || state == "running") {
				return id, supersedePending(ctx, tx, id, in, stamp)
			}
			return id, nil
		case e == nil:
			_, e = tx.ExecContext(ctx, `UPDATE task_triggers SET trigger_key=NULL WHERE trigger_key=?`, *in.TriggerKey)
			if e != nil {
				return 0, e
			}
		case !errors.Is(e, sql.ErrNoRows):
			return 0, e
		}
	}
	e = tx.QueryRowContext(ctx, `SELECT id FROM tasks WHERE dedupe_key=? AND payload=? AND (state IN ('queued','retry_wait') OR (? AND state='running')) ORDER BY id LIMIT 1`, in.DedupeKey, payload, in.JoinRunning).Scan(&id)
	if errors.Is(e, sql.ErrNoRows) {
		retries := 0
		if in.MaxRetries != nil {
			retries = *in.MaxRetries
		} else if in.Kind == "fetch" {
			var raw string
			if e := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT value FROM settings WHERE key='system.fetch_retry_count'),'3')`).Scan(&raw); e != nil {
				return 0, e
			}
			n, e := strconv.Atoi(strings.TrimSpace(raw))
			retries = 3
			if e == nil && n >= 0 && n <= 10 {
				retries = n
			}
		}
		e = tx.QueryRowContext(ctx, `INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,payload,max_retries,attempts,due_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?) RETURNING id`, in.Kind, in.ResourceKey, in.DedupeKey, in.Label, payload, retries, max(in.InitialAttempts, 0), due, stamp, stamp).Scan(&id)
	}
	if e != nil {
		return 0, e
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO task_triggers(task_id,trigger_mode,trigger_key,created_at) VALUES(?,?,?,?)`, id, in.TriggerMode, in.TriggerKey, stamp); e != nil {
		return 0, e
	}
	if in.SupersedePending {
		return id, supersedePending(ctx, tx, id, in, stamp)
	}
	return id, nil
}

// Both updates run in the same immediate transaction. Only tasks actually retired invalidate plans.
func retire(ctx context.Context, tx *sql.Tx, now float64, code, where string, args ...any) (int, error) {
	rows, e := tx.QueryContext(ctx, `UPDATE tasks SET state='superseded',error_code=?,approval_pending=0,owner=NULL,lease_until=NULL,due_at=?,updated_at=? WHERE state IN ('queued','retry_wait') AND `+where+` RETURNING id`, append([]any{code, now, now}, args...)...)
	if e != nil {
		return 0, e
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if e = rows.Scan(&id); e != nil {
			rows.Close()
			return 0, e
		}
		ids = append(ids, id)
	}
	if e = rows.Err(); e != nil {
		rows.Close()
		return 0, e
	}
	if e = rows.Close(); e != nil {
		return 0, e
	}
	for _, id := range ids {
		if _, e = tx.ExecContext(ctx, `UPDATE deployment_plans SET state='superseded' WHERE task_id=? AND state IN ('pending','approved','blocked')`, id); e != nil {
			return 0, e
		}
	}
	return len(ids), nil
}
func supersedePending(ctx context.Context, tx *sql.Tx, id int64, in EnqueueRequest, now float64) error {
	_, e := retire(ctx, tx, now, "target_replaced", `dedupe_key=? AND id!=? AND NOT EXISTS(SELECT 1 FROM task_triggers g WHERE g.task_id=tasks.id AND g.trigger_mode!=?)`, in.DedupeKey, id, in.TriggerMode)
	return e
}
func (q *Queue) SupersedeObsolete(ctx context.Context, rules int, now time.Time) (int, error) {
	n := 0
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		base := `kind='deploy' AND owner IS NULL AND `
		a, e := retire(ctx, tx, epoch(now), "selection_rules_changed", base+`json_extract(payload,'$.manual') AND json_extract(payload,'$.selection_revision') IS NOT ?`, rules)
		if e != nil {
			return e
		}
		b, e := retire(ctx, tx, epoch(now), "target_replaced", base+`NOT COALESCE(json_extract(payload,'$.manual'),0) AND NOT EXISTS (SELECT 1 FROM executor_desired_state d WHERE d.executor_id=json_extract(tasks.payload,'$.executor_id') AND d.desired_state_revision IS NOT NULL AND d.desired_state_revision IS json_extract(tasks.payload,'$.desired_revision'))`)
		n = a + b
		return e
	})
	if e != nil {
		return 0, e
	}
	return n, nil
}
func (q *Queue) Cancel(ctx context.Context, id int64, now time.Time) (bool, error) {
	var cancelled bool
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		var e error
		cancelled, e = cancelTaskTx(ctx, tx, id, now)
		return e
	})
	return cancelled && e == nil, e
}
