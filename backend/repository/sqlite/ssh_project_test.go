package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/sshruntime"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sshOwnerFixture(t *testing.T) (*Queue, deployenv.SSHProjectOwner) {
	t.Helper()
	q, _ := newTestQueue(t)
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(`["docker", "isolated-daemon"]`)))
	execQueue(t, q, `INSERT INTO credentials(id,name,type,token,secrets,created_at,updated_at) VALUES(50,'target','ssh','','{"auth_method":"password","password":"target-only"}','now','now'),(51,'jump','ssh','','{"auth_method":"password","password":"jump-only"}','now','now');INSERT INTO deployment_environments(id,name,type,config,credential_id,created_at,updated_at) VALUES(50,'target','ssh','{}',50,'now','now'),(51,'jump','ssh','{"allow_proxy":true}',51,'now','now');INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'tracker','now','now');INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_type,source_key,source_config,created_at,updated_at) VALUES(10,71,'container','image','{}','now','now');INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,update_mode,target_ref,created_at,updated_at) VALUES(20,'bound','ssh',50,'tracker','immediate','{"mode":"ssh_compose","project":"app","tool":"docker_compose","working_dir":"/linked","config_files":["compose.yaml"],"write_strategy":"source"}','now','now');INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(20,'selected',10,'stable','now','now');INSERT INTO ssh_compose_ownership(executor_id,runtime_key,project,working_dir) VALUES(20,?,'app','/real')`, key)
	return q, deployenv.SSHProjectOwner{RuntimeKey: key, Project: "app", Directory: "/real"}
}
func TestSSHProjectReservation(t *testing.T) {
	q, owner := sshOwnerFixture(t)
	ctx := t.Context()
	execQueue(t, q, `DELETE FROM ssh_compose_ownership`)
	var raw string
	if err := q.db.QueryRow(`SELECT target_ref FROM executors WHERE id=20`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	ref, err := materialJSON(&raw)
	if err != nil {
		t.Fatal(err)
	}
	v := validatedExecutor{DeploymentEnvironmentType: "ssh", DeploymentEnvironmentID: 50, TargetRefMap: ref}
	r := sshReservation{owner: owner}
	if err := q.transaction(ctx, func(tx *sql.Tx) error {
		var err error
		r.inputs, err = q.reservationInputs(ctx, tx, 20, 50, ref)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	save := func() error {
		return q.transaction(ctx, func(tx *sql.Tx) error { return q.reserveSSHProject(ctx, tx, 20, v, r) })
	}
	if err := save(); err != nil {
		t.Fatal(err)
	}
	r.owner.RuntimeKey = strings.Repeat("b", 64)
	if err := save(); err != errSSHReservation {
		t.Fatal("reassigned verified engine", err)
	}
	r.owner = owner
	execQueue(t, q, `UPDATE credentials SET secrets='{}' WHERE id=50`)
	if err := save(); err != errSSHReservation {
		t.Fatal("accepted a stale connection", err)
	}
	eqQuery(t, q, owner.RuntimeKey, `SELECT runtime_key FROM ssh_compose_ownership WHERE executor_id=20`)
}
func TestSSHProjectOwner(t *testing.T) {
	for _, mode := range []string{"unchanged", "missing", "unverified", "locked", "no-binding", "other-engine", "other-project", "other-directory", "changed-binding", "changed-config", "rotated-key", "lock-during-read"} {
		t.Run(mode, func(t *testing.T) {
			q, o := sshOwnerFixture(t)
			sql := map[string]string{"missing": "DELETE FROM ssh_compose_ownership", "unverified": "UPDATE ssh_compose_ownership SET runtime_key=NULL", "locked": "INSERT INTO executor_snapshots(executor_id,locked,created_at,updated_at) VALUES(20,1,'now','now')", "no-binding": "DELETE FROM executor_service_bindings"}
			if s := sql[mode]; s != "" {
				execQueue(t, q, s)
			}
			calls := 0
			e := q.CheckSSHProjectOwner(t.Context(), 20, func(context.Context, deployenv.Material, *deployenv.Material, fields) (deployenv.SSHProjectOwner, error) {
				calls++
				switch mode {
				case "other-engine":
					o.RuntimeKey = strings.Repeat("a", 64)
				case "other-project":
					o.Project = "other"
				case "other-directory":
					o.Directory = "/linked"
				case "changed-binding":
					execQueue(t, q, `UPDATE executor_service_bindings SET service='other'`)
				case "changed-config":
					execQueue(t, q, `UPDATE executors SET target_ref=json_set(target_ref,'$.working_dir','/another-link')`)
				case "rotated-key":
					execQueue(t, q, `UPDATE credentials SET secrets='{}' WHERE id=50`)
				case "lock-during-read":
					execQueue(t, q, sql["locked"])
				}
				return o, nil
			})
			if (e == nil) != (mode == "unchanged") || (calls == 0) != (sql[mode] != "") {
				t.Fatal("ownership check", mode, calls, e)
			}
			eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
		})
	}
}
func TestLiveSSHProjectOwner(t *testing.T) {
	p := os.Getenv("RT_SSH_HANDSHAKE")
	if p == "" {
		t.Skip("requires isolated SSH/SFTP pair")
	}
	if filepath.Base(p) != "access.json" || filepath.Dir(filepath.Dir(p)) != "/data/temp" {
		t.Fatal("fixture scope")
	}
	var v struct {
		Target, Jump       int
		TargetPin, JumpPin string
	}
	b, e := os.ReadFile(p)
	if e != nil || json.Unmarshal(b, &v) != nil {
		t.Fatal("fixture missing")
	}
	q, _ := sshOwnerFixture(t)
	config := func(port int, pin string) fields {
		return fields{"host": "127.0.0.1", "username": "fixture", "host_key": pin, "port": port}
	}
	m, j := config(v.Target, v.TargetPin), config(v.Jump, v.JumpPin)
	set := func(id int, v fields) {
		b, _ := json.Marshal(v)
		execQueue(t, q, `UPDATE deployment_environments SET config=? WHERE id=?`, string(b), id)
	}
	set(50, m)
	check := func(ok bool) {
		t.Helper()
		e := q.CheckSSHProjectOwner(t.Context(), 20, sshruntime.ReadProjectOwner)
		if (e == nil) != ok {
			t.Fatal("live ownership", e)
		}
	}
	check(true)
	m["proxy_connection_id"] = 51
	j["allow_proxy"] = true
	set(50, m)
	set(51, j)
	check(true)
	execQueue(t, q, `UPDATE ssh_compose_ownership SET working_dir='/linked'`)
	check(false)
	execQueue(t, q, `UPDATE ssh_compose_ownership SET working_dir='/ordinary';UPDATE executors SET target_ref=json_set(target_ref,'$.working_dir','/ordinary')`)
	check(false)
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
}
