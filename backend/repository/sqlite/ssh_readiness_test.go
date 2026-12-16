package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"testing"
)

func TestSSHReadinessOwnership(t *testing.T) {
	for _, mode := range []string{"healthy", "own-lock", "other-lock", "wrong-snapshot-owner", "no-binding", "config-before", "config-during", "binding-during", "lock-during", "credential-during", "transport-error", "target-changed"} {
		t.Run(mode, func(t *testing.T) {
			q, owner := sshOwnerFixture(t)
			var raw string
			if e := q.db.QueryRow(`SELECT target_ref FROM executors WHERE id=20`).Scan(&raw); e != nil {
				t.Fatal(e)
			}
			ref, e := materialJSON(&raw)
			if e != nil {
				t.Fatal(e)
			}
			config := fields{"id": json.Number("20"), "deployment_environment_id": json.Number("50"), "target_ref": ref, "service_bindings": []any{fields{"service": "selected", "tracker_source_id": 10, "channel_name": "stable"}}}
			row := fields{"id": "new", "image_id": "digest", "image": "nginx:2", "state": fields{"Running": true}, "restart_count": 0}
			current := fields{"kind": "ssh_compose", "images": fields{"selected": "nginx:2"}, "containers": fields{"selected": []any{row}}}
			v := fields{"target": current, "baseline": fields{"containers": fields{"selected": []any{fields{"id": "old"}}}}, "readiness_context": fields{"targets": fields{"selected": "nginx:2"}, "expected": fields{"selected": "digest"}, "counts": fields{"selected": 1}}}
			lock := `INSERT INTO executor_snapshots(id,executor_id,locked,created_at,updated_at) VALUES(100,20,1,'now','now')`
			switch mode {
			case "own-lock":
				execQueue(t, q, lock)
				v["diagnostics"] = fields{"snapshot_id": json.Number("100")}
			case "other-lock":
				execQueue(t, q, lock)
			case "wrong-snapshot-owner":
				execQueue(t, q, `INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,update_mode,target_ref,created_at,updated_at) VALUES(21,'other','ssh',50,'tracker','immediate','{}','now','now');INSERT INTO executor_snapshots(id,executor_id,locked,created_at,updated_at) VALUES(100,21,1,'now','now')`)
				v["diagnostics"] = fields{"snapshot_id": json.Number("100")}
			case "no-binding":
				execQueue(t, q, `DELETE FROM executor_service_bindings`)
			case "config-before":
				execQueue(t, q, `UPDATE executors SET target_ref=json_set(target_ref,'$.working_dir','/other')`)
			}
			calls := 0
			probe := q.SSHDeploymentReadiness(func(ctx context.Context, m deployenv.Material, j *deployenv.Material, got fields, o deployenv.SSHProjectOwner, names []string) (fields, error) {
				calls++
				if o != owner || len(names) != 1 || names[0] != "selected" || m.ID != 50 {
					t.Fatal("observer scope")
				}
				switch mode {
				case "config-during":
					execQueue(t, q, `UPDATE executors SET target_ref=json_set(target_ref,'$.working_dir','/other')`)
				case "binding-during":
					execQueue(t, q, `UPDATE executor_service_bindings SET service='other'`)
				case "lock-during":
					execQueue(t, q, lock)
				case "credential-during":
					execQueue(t, q, `UPDATE credentials SET secrets='{"auth_method":"password","password":"new-password"}' WHERE id=50`)
				case "transport-error":
					return nil, errors.New("fixture SSH unavailable")
				case "target-changed":
					current["images"] = fields{"selected": "nginx:3"}
				}
				return current, nil
			})
			result, e := probe(t.Context(), config, v)
			success := mode == "healthy" || mode == "own-lock" || mode == "target-changed"
			if (e == nil) != success {
				t.Fatal(mode, result, e)
			}
			if success {
				want := "healthy"
				if mode == "target-changed" {
					want = "superseded"
				}
				if result["outcome"] != want {
					t.Fatal(result)
				}
			}
			early := mode == "other-lock" || mode == "wrong-snapshot-owner" || mode == "no-binding" || mode == "config-before"
			if (calls == 0) != early {
				t.Fatal("remote call before ownership validation", calls)
			}
			eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
			if mode == "own-lock" {
				eqQuery(t, q, "1", `SELECT locked FROM executor_snapshots WHERE id=100`)
			}
		})
	}
}
