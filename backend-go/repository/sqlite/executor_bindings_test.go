package sqlite

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleasedExecutorBindings(t *testing.T) {
	dir := os.Getenv("RT_BINDING_READBACK")
	if dir == "" {
		t.Skip("requires the released executor reader")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Phase, Revision string
		DB              int
		Executor        int64 `json:"executor_id"`
		Manual, Targets []fields
		ManualRequest   struct {
			Payload string
			Scope   string `json:"resource_key"`
		} `json:"manual_request"`
		Tracker       string
		Previous      json.RawMessage
		PriorRevision string `json:"previous_revision"`
		Handoff       dispatchFixture
	}
	if err = json.Unmarshal(raw, &cases); err != nil || len(cases) != 7 {
		t.Fatal(err, len(cases))
	}
	for _, c := range cases {
		t.Run(c.Phase, func(t *testing.T) {
			q, e := OpenQueue(t.Context(), filepath.Join(dir, fmt.Sprint(c.DB)))
			if e != nil {
				t.Fatal(e)
			}
			defer q.Close()
			checkReleasedHandoff(t, q, filepath.Join(dir, fmt.Sprint(c.DB)), c.Executor, c.Revision, c.Phase, c.Handoff)
			var expected string
			if e = q.db.QueryRow(`SELECT desired_target FROM executor_desired_state WHERE executor_id=?`, c.Executor).Scan(&expected); e != nil {
				t.Fatal(e)
			}
			// Replay queue admission on the original timeline, not on the rewound publication fixture.
			if c.Phase == "only-c" || c.Phase == "partial" {
				archived, err := OpenQueue(t.Context(), cloneFetchSnapshot(t, q, filepath.Join(dir, fmt.Sprint(c.DB))))
				if err != nil {
					t.Fatal(err)
				}
				defer archived.Close()
				replayAutomaticRequest(t, archived, c.Phase)
				execQueue(t, q, `DELETE FROM task_triggers; DELETE FROM tasks`)
			}
			execQueue(t, q, `DELETE FROM executor_desired_state WHERE executor_id=?`, c.Executor)
			if c.PriorRevision != "" {
				execQueue(t, q, `INSERT INTO executor_desired_state(executor_id,desired_state_revision,desired_target,desired_target_fingerprint,pending,created_at,updated_at) VALUES(?,?,json(?),json(?),1,'before','before')`, c.Executor, c.PriorRevision, string(c.Previous), string(c.Previous))
			}
			e = q.transaction(t.Context(), func(tx *sql.Tx) error {
				bindings, e := executorBindings(t.Context(), tx, c.Executor)
				if e != nil {
					return e
				}
				if len(bindings) != len(c.Manual) {
					t.Fatalf("bindings %d vs %d", len(bindings), len(c.Manual))
				}
				p, err := materialJSON(&c.ManualRequest.Payload)
				if err != nil {
					return err
				}
				assertBindingJSON(t, c.Manual, p["targets"])
				if err := verifyLegacyManual(t.Context(), tx, p, c.ManualRequest.Scope); err != nil {
					return err
				}
				if bindings[0].service.Valid {
					delete(p, "policy_bindings")
					if err := verifyLegacyManual(t.Context(), tx, p, c.ManualRequest.Scope); err == nil {
						t.Fatal("accepted missing released service bindings")
					}
				}
				for j, b := range bindings {
					m := c.Manual[j]
					if m["tracker_name"] != b.tracker || m["source_id"] != float64(b.source) || m["channel"] != b.channel {
						t.Fatalf("binding %d: %+v vs %v", j, b, m)
					}
					var coordinate any
					if b.target != nil {
						coordinate = []any{b.target["deploy_alias"], b.target["digest"]}
					}
					wantFields := fields{"target": coordinate, "chart_version": b.target["chart_version"], "chart_digest": b.target["chart_digest"], "selection_revision": b.target["selection_revision"]}
					for name, got := range wantFields {
						assertBindingJSON(t, m[name], got)
					}
				}
				vector, rev, e := bindingVector(bindings)
				if e != nil {
					return e
				}
				if c.Phase != "partial" {
					assertBindingJSON(t, c.Targets, vector)
					if rev != c.Revision {
						t.Fatalf("revision %s != %s", rev, c.Revision)
					}
				}
				return nil
			})
			if e != nil {
				t.Fatal(e)
			}
			if c.Phase != "partial" {
				replayDesired(t, q, c.Executor, "not this tracker", false)
				replayDesired(t, q, c.Executor, c.Tracker, true)
				replayDesired(t, q, c.Executor, c.Tracker, false)
			}
			eqQuery(t, q, expected, `SELECT desired_target FROM executor_desired_state WHERE executor_id=? AND desired_target_fingerprint=desired_target AND desired_state_revision=? AND pending`, c.Executor, c.Revision)
			if c.Phase == "cross-tracker" {
				execQueue(t, q, `UPDATE executor_desired_state SET pending=0,desired_state_revision='legacy',last_completed_revision='legacy',claimed_by='unchanged',next_eligible_at='later' WHERE executor_id=?`, c.Executor)
				replayDesired(t, q, c.Executor, "other-container", false)
				eqQuery(t, q, c.Revision, `SELECT last_completed_revision FROM executor_desired_state WHERE executor_id=? AND NOT pending AND desired_state_revision=last_completed_revision AND claimed_by='unchanged' AND next_eligible_at='later'`, c.Executor)
			}
		})
	}
}

func assertBindingJSON(t *testing.T, want, got any) {
	t.Helper()
	a, e := json.Marshal(want)
	if e != nil {
		t.Fatal(e)
	}
	b, e := json.Marshal(got)
	if e != nil {
		t.Fatal(e)
	}
	if string(a) != string(b) {
		t.Fatalf("want %s\ngot %s", a, b)
	}
}

func TestBindingVector(t *testing.T) {
	d := "SHA256:" + strings.Repeat("A", 64)
	p := fields{"version": "2.0", "logical_version": "2.0.1", "chart_version": "2.0+build", "tag_name": "v2", "commit_sha": d, "selection_revision": "one"}
	b := executorBinding{kind: "helm", tracker: "包", source: 3, channel: "stable"}
	var e error
	b.target, e = b.selectedTarget(p)
	if e != nil {
		t.Fatal(e)
	}
	if b.target["digest"] != strings.ToLower(d) || b.target["chart_digest"] != d || b.target["chart_version"] != "2.0+build" || b.target["service"] != nil {
		t.Fatal(b.target)
	}
	c := executorBinding{kind: "container", tracker: "api", source: 5, channel: "stable", service: sql.NullString{String: "web", Valid: true}}
	c.target, e = c.selectedTarget(fields{"tag_name": "2.0", "version": "2.0", "commit_sha": "not a digest"})
	if e != nil || c.target["identity_key"] != "2.0@no_digest" || c.target["chart_version"] != nil {
		t.Fatal(e, c.target)
	}
	targets, rev, e := bindingVector([]executorBinding{b, c, {}})
	if e != nil || len(targets) != 2 || targets[0]["tracker_name"] != "api" {
		t.Fatal(rev, e)
	}
	b.target["selection_revision"] = "two"
	b.target["display_version"] = "other"
	_, same, e := bindingVector([]executorBinding{c, b})
	if e != nil || same != rev {
		t.Fatal(same, e)
	}
	b.target["chart_digest"] = "changed"
	_, next, e := bindingVector([]executorBinding{c, b})
	if e != nil || next == rev {
		t.Fatal(next, e)
	}
	_, empty, e := bindingVector(nil)
	if e != nil || empty != "" {
		t.Fatal(empty, e)
	}
}
