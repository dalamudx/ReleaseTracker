package sqlite

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// This reads the dedicated engine's native inspect and uses its published port, not a fixture port.
func TestDedicatedContainerAutoProbe(t *testing.T) {
	socket := os.Getenv("RT_AUTO_SOCKET")
	if socket == "" {
		t.Skip("requires dedicated engine and published port")
	}
	kind := os.Getenv("RT_ENGINE_KIND")
	raw, err := os.ReadFile(os.Getenv("RT_AUTO_INSPECT"))
	if err != nil {
		t.Fatal(err)
	}
	r := string(raw)
	ins, err := materialJSON(&r)
	if err != nil {
		t.Fatal(err)
	}
	name := strings.TrimPrefix(str(ins["Name"]), "/")
	cfg, _ := ins["Config"].(fields)
	image := str(cfg["Image"])
	if image == "" {
		image = str(ins["ImageName"])
	}
	dir := filepath.Join(filepath.Dir(os.Getenv("RT_AUTO_INSPECT")), "queue")
	if phase := os.Getenv("RT_AUTO_EXPECTED"); phase != "probe_connection_refused" {
		q, err := OpenQueue(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		defer q.Close()
		at := int64(1002)
		if phase == "rebound" {
			at = 1004
			execQueue(t, q, `UPDATE executor_service_bindings SET service='worker' WHERE executor_id=1`)
		}
		if phase == "probe_passed" {
			at = 1006
		}
		q.now = func() time.Time { return time.Unix(at, 0).UTC() }
		if _, err = q.RecoverExpired(t.Context(), true); err != nil {
			t.Fatal(err)
		}
		if c, e := q.Claim(t.Context(), "deploy", time.Minute, 1); c != nil || e != nil {
			t.Fatal("redeployment", c, e)
		}
		observeHealthyNative(t, q)
		if phase == "extra_replica" || phase == "rebound" {
			eqQuery(t, q, "waiting:unknown", `SELECT state||':'||outcome FROM deployment_observations`)
			eqQuery(t, q, "1:1", `SELECT count(*)||':'||max(attempts) FROM tasks`)
			if phase == "rebound" {
				execQueue(t, q, `UPDATE executor_service_bindings SET service='api' WHERE executor_id=1`)
			}
			return
		}
		if ok, e := q.FinalizeReadiness(t.Context()); !ok || e != nil {
			t.Fatal(ok, e)
		}
		eqQuery(t, q, "1:1:succeeded:probe_passed", `SELECT count(*)||':'||max(attempts)||':'||max(state)||':'||json_extract(result,'$.health_check.services[0].message') FROM tasks`)
		eqQuery(t, q, "1:succeeded", `SELECT count(*)||':'||max(state) FROM task_attempts`)
		return
	}
	q, _, _ := runExecutorFixture(t)
	execQueue(t, q, `UPDATE deployment_environments SET type=?,config=json_object('socket',?) WHERE id=1`, kind, socket)
	execQueue(t, q, `UPDATE executors SET deployment_environment_type=?,target_ref=json_object('mode','container','container_name',?) WHERE id=1`, kind, name)
	executor := fields{"id": 1, "name": name, "deployment_environment_type": kind, "deployment_environment_id": 1, "target_ref": fields{"mode": "container", "container_name": name}, "health_check": fields{"strategy": "auto", "attempt_timeout_seconds": 3, "readiness_attempt_timeout_seconds": 5, "readiness_interval_seconds": 1, "readiness_stable_seconds": 0}}
	if strategy := os.Getenv("RT_AUTO_MODE"); strategy == "tcp" || strategy == "http" {
		profile := executor["health_check"].(fields)
		profile["strategy"] = strategy
		settings := fields{"host": "unused.invalid", "port": 8080}
		if strategy == "http" {
			settings["path"] = "/ready"
			settings["expected_body_regex"] = "^ready$"
		}
		profile[strategy] = settings
	}
	target := fields{"kind": "container", "containers": fields{"container": []any{fields{"id": ins["Id"], "image_id": ins["Image"], "image": image, "restart_count": ins["RestartCount"]}}}}
	if os.Getenv("RT_AUTO_MODE") == "compose" {
		execQueue(t, q, `UPDATE executors SET tracker_source_id=NULL,channel_name=NULL,target_ref='{"mode":"docker_compose","project":"readiness"}' WHERE id=1; INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(1,'api',10,'stable','now','now')`)
		executor["target_ref"] = fields{"mode": "docker_compose", "project": "readiness", "config_files": []any{}, "services": []any{}}
		executor["service_bindings"] = []any{fields{"service": "api", "tracker_source_id": 10, "channel_name": "stable"}}
		members := target["containers"].(fields)
		members["api"] = members["container"]
		delete(members, "container")
		target["kind"] = "docker_compose"
	}
	seedAutoObservation(t, q, executor, target, image)
	q.now = func() time.Time { return time.Unix(1000, 0).UTC() }
	observeHealthyNative(t, q)
	eqQuery(t, q, "waiting:probe_connection_refused", `SELECT state||':'||json_extract(result,'$.message') FROM deployment_observations`)
	var file string
	if err := q.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&file); err != nil {
		t.Fatal(err)
	}
	execQueue(t, q, `VACUUM INTO ?`, filepath.Join(dir, "releases.db"))
	b, err := os.ReadFile(filepath.Join(filepath.Dir(file), "system-secrets.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "system-secrets.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
}

// This begins after acknowledged submission. Only inspect GETs may be sent to the engine.
func TestContainerAutoReadinessAfterRestart(t *testing.T) {
	for _, kind := range []string{"docker", "podman"} {
		t.Run(kind, func(t *testing.T) {
			q, _, _ := runExecutorFixture(t)
			ctx := t.Context()
			var filename string
			if err := q.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&filename); err != nil {
				t.Fatal(err)
			}
			root := filepath.Dir(filename)
			socket := filepath.Join(t.TempDir(), "probe.sock")
			ln, err := net.Listen("unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			closed, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			addr := closed.Addr().String()
			port := closed.Addr().(*net.TCPAddr).Port
			closed.Close()
			id := strings.Repeat("a", 64)
			image := "sha256:" + strings.Repeat("b", 64)
			path := "/containers/" + id + "/json"
			if kind == "podman" {
				path = "/v4.0.0/libpod" + path
			}
			var reads atomic.Int32
			var drift atomic.Bool
			srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != path {
					t.Errorf("unexpected engine request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
					return
				}
				reads.Add(1)
				iid := image
				if drift.Load() {
					iid = "sha256:" + strings.Repeat("c", 64)
				}
				json.NewEncoder(w).Encode(fields{"Id": id, "Name": "/nginx", "Image": iid, "State": fields{"Running": true, "Status": "running"}, "Config": fields{"Image": "nginx:2"}, "RestartCount": 0, "NetworkSettings": fields{"Ports": fields{"80/tcp": []any{fields{"HostIp": "192.0.2.1", "HostPort": strconv.Itoa(port)}}}}})
			})}
			go srv.Serve(ln)
			defer srv.Close()
			execQueue(t, q, `UPDATE deployment_environments SET type=?,config=json_object('socket',?) WHERE id=1`, kind, "unix://"+socket)
			execQueue(t, q, `UPDATE executors SET deployment_environment_type=?,target_ref=json_set(target_ref,'$.container_id',?) WHERE id=1`, kind, id)
			profile := fields{"strategy": "auto", "attempt_timeout_seconds": 1, "readiness_attempt_timeout_seconds": 2, "readiness_interval_seconds": 1, "readiness_stable_seconds": 0}
			cfg := fields{"id": 1, "name": "demo", "deployment_environment_type": kind, "deployment_environment_id": 1, "target_ref": fields{"mode": "container", "container_name": "nginx"}, "health_check": profile}
			target := fields{"kind": "container", "containers": fields{"container": []any{fields{"id": id, "image_id": image, "image": "nginx:2", "restart_count": 0}}}}
			seedAutoObservation(t, q, cfg, target, "nginx:2")
			at := time.Unix(1000, 0).UTC()
			clock := func() time.Time { return at }
			q.now = clock
			observe := func() {
				t.Helper()
				observeHealthyNative(t, q)
				at = at.Add(2 * time.Second)
			}
			observe()
			eqQuery(t, q, "waiting:probe_connection_refused", `SELECT state||':'||json_extract(result,'$.message') FROM deployment_observations WHERE task_id=100`)
			q.Close()
			q, err = OpenQueue(ctx, root)
			if err != nil {
				t.Fatal(err)
			}
			defer q.Close()
			q.now = clock
			if _, err = q.RecoverExpired(ctx, true); err != nil {
				t.Fatal(err)
			}
			if c, err := q.Claim(ctx, "deploy", time.Minute, 1); c != nil || err != nil {
				t.Fatal("redeployment", c, err)
			}
			open, err := net.Listen("tcp4", addr)
			if err != nil {
				t.Fatal(err)
			}
			defer open.Close()
			drift.Store(true)
			observe()
			eqQuery(t, q, "waiting:unknown", `SELECT state||':'||outcome FROM deployment_observations WHERE task_id=100`)
			drift.Store(false)
			execQueue(t, q, `UPDATE executors SET target_ref=json_set(target_ref,'$.container_name','other') WHERE id=1`)
			n := reads.Load()
			observe()
			if reads.Load() != n {
				t.Fatal("read after rebind")
			}
			eqQuery(t, q, "waiting:unknown", `SELECT state||':'||outcome FROM deployment_observations WHERE task_id=100`)
			execQueue(t, q, `UPDATE executors SET target_ref=json_set(target_ref,'$.container_name','nginx') WHERE id=1`)
			observe()
			eqQuery(t, q, "finalizing:healthy", `SELECT state||':'||outcome FROM deployment_observations WHERE task_id=100`)
			if ok, err := q.FinalizeReadiness(ctx); !ok || err != nil {
				t.Fatal(ok, err)
			}
			eqQuery(t, q, "1:1:succeeded", `SELECT count(*)||':'||max(attempts)||':'||max(state) FROM tasks`)
			eqQuery(t, q, "1:succeeded", `SELECT count(*)||':'||max(state) FROM task_attempts WHERE task_id=100`)
		})
	}
}

func observeHealthyNative(t *testing.T, q *Queue) {
	t.Helper()
	ok, err := q.ObserveReadiness(t.Context(), func(context.Context, fields, fields) (fields, error) {
		return fields{"outcome": "healthy", "services": []any{}}, nil
	})
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
}

func seedAutoObservation(t *testing.T, q *Queue, cfg, target fields, image string) {
	t.Helper()
	conf, _ := json.Marshal(cfg)
	v := fields{"target": target, "to_version": image}
	if target["kind"] == "docker_compose" {
		v["services"] = []any{fields{"service": "api", "to_version": image}}
	}
	ver, _ := json.Marshal(v)
	execQueue(t, q, `INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,payload,state,result,due_at,created_at,updated_at,max_retries,attempts) VALUES(100,'deploy','readiness:100','auto-fixture','observer','{"executor_id":1}','running','{"run_id":100,"mutation_complete":true}',1000,1000,1000,0,1);INSERT INTO task_attempts(task_id,attempt,owner,started_at,state) VALUES(100,1,'fixture',1000,'running');INSERT INTO executor_run_history(id,executor_id,status,started_at,created_at,diagnostics) VALUES(100,1,'health_checking','1970-01-01T00:16:40','1970-01-01T00:16:40','{}')`)
	execQueue(t, q, `INSERT INTO deployment_observations(task_id,run_id,executor_id,resource_scope,executor_config,verification,finalization,started_at,deadline,due_at) VALUES(100,100,1,'*',?,?,'{}',1000,1100,1000)`, string(conf), string(ver))
}
