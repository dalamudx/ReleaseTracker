package sqlite

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	rt "github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
)

// Exercise capture, confirmation, checkpoint, native cutover and verification on an isolated socket.
func TestEngineSnapshotHistory(t *testing.T) {
	for _, kind := range []string{"docker", "podman"} {
		modes := []string{"container", "docker_compose"}
		if kind == "podman" {
			modes = append(modes, "compose_without_pod")
		}
		for _, mode := range modes {
			t.Run(kind+"/"+mode, func(t *testing.T) {
				t.Parallel()
				engineSnapshotHistory(t, kind, mode != "container", kind == "podman" && mode == "docker_compose")
			})
		}
	}
}

func engineSnapshotHistory(t *testing.T, kind string, group, podBacked bool) {
	ctx := t.Context()
	q, token, _ := runExecutorFixture(t)
	podman := kind == "podman"
	prefix := "/v4.0.0/libpod"
	if podBacked {
		prefix = "/v5.4.2/libpod"
	}
	image := "sha256:" + strings.Repeat("f", 64)
	pod, peer := strings.Repeat("d", 64), strings.Repeat("c", 64)
	original := strings.Repeat("a", 64)
	var mu sync.Mutex
	pin := "nginx@sha256:" + strings.Repeat("7", 64)
	var created int
	var localImage string
	containers := map[string]fields{}
	add := func(id, name, service string, memory any, running bool) {
		state := fields{"Running": running, "Paused": false, "Dead": false, "Restarting": false, "StartedAt": "now", "Status": "created"}
		cfg := fields{"Image": "nginx:1"}
		c := fields{"Id": id, "Name": name, "Config": cfg, "HostConfig": fields{"Memory": memory}, "Image": image, "State": state, "RestartCount": 0}
		if group {
			cfg["Labels"] = fields{"com.docker.compose.project": "review", "com.docker.compose.service": service, "com.docker.compose.container-number": "1"}
			if podBacked {
				c["Pod"] = pod
			}
		}
		containers[id] = c
	}
	add(original, "nginx", "api", 1024, true)
	if group {
		add(peer, "peer", "worker", 4096, true)
		execQueue(t, q, `UPDATE executors SET tracker_source_id=NULL,channel_name=NULL,target_ref='{"mode":"docker_compose","project":"review","services":[{"service":"api"},{"service":"worker"}]}'; INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(1,'api',10,'stable','now','now')`)
	} else {
		execQueue(t, q, `UPDATE executors SET target_ref=json_set(target_ref,'$.container_id',?)`, original)
	}
	socket := filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path := strings.TrimPrefix(r.URL.Path, prefix)
		reply := json.NewEncoder(w).Encode
		switch path {
		case "/info":
			reply(fields{"ID": "fixture-daemon", "Host": fields{"CgroupVersion": "v2"}})
		case "/images/" + image + "/json":
			reply(fields{"Id": localImage, "RepoDigests": []string{pin}})
		case "/containers/json", "/pods/" + pod + "/json":
			list := []fields{}
			for _, c := range containers {
				list = append(list, fields{"Id": c["Id"], "Name": c["Name"]})
			}
			if path == "/containers/json" {
				reply(list)
			} else {
				reply(fields{"Id": pod, "Name": "review", "InfraContainerID": strings.Repeat("e", 64), "Containers": list})
			}
		case "/containers/create":
			var body fields
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				return
			}
			var memory, labels, iid any
			name := r.URL.Query().Get("name")
			if podman {
				name, iid, labels = str(body["name"]), body["image"], body["labels"]
				memory = body["resource_limits"].(fields)["memory"].(fields)["limit"]
			} else {
				iid, labels, memory = body["Image"], body["Labels"], body["HostConfig"].(fields)["Memory"]
			}
			if iid != image || group && labels.(fields)["com.docker.compose.service"] != "api" || podBacked && body["pod"] != pod || !podBacked && body["pod"] != nil {
				t.Error("incorrect restore target")
			}
			created++
			id := fmt.Sprintf("%064x", created)
			add(id, name, "api", memory, false)
			containers[id]["Config"].(fields)["Image"] = image
			if labels != nil {
				containers[id]["Config"].(fields)["Labels"] = labels
			}
			w.WriteHeader(http.StatusCreated)
			reply(fields{"Id": id})
		default:
			id, action, _ := strings.Cut(strings.TrimPrefix(path, "/containers/"), "/")
			c := containers[id]
			if c == nil || id == peer && r.Method != "GET" {
				t.Error("unexpected target", path)
				http.NotFound(w, r)
				return
			}
			switch action {
			case "json":
				reply(c)
				return
			case "rename":
				c["Name"] = r.URL.Query().Get("name")
			case "stop", "start":
				c["State"].(fields)["Running"] = action == "start"
			case "":
				delete(containers, id)
				if podman {
					reply([]fields{{"Id": id}})
					return
				}
			default:
				t.Error("unexpected operation", path)
			}
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	srv.Listener.Close()
	srv.Listener = l
	srv.Start()
	defer srv.Close()
	execQueue(t, q, `UPDATE executors SET deployment_environment_type=?`, kind)
	execQueue(t, q, `UPDATE deployment_environments SET type=?,config=json_object('socket',?)`, kind, "unix://"+socket)
	if podBacked {
		execQueue(t, q, `UPDATE deployment_environments SET config=json_set(config,'$.api_version','v5.4.2')`)
		for key, value := range map[string]string{"$.api_version": "v5/other", "$.other": "1"} {
			err := q.transaction(ctx, func(tx *sql.Tx) error {
				if _, err := tx.Exec(`UPDATE deployment_environments SET config=json_set(config,?,?)`, key, value); err != nil {
					t.Fatal(err)
				}
				_, err := storedExecutorSnapshot(ctx, tx, 1, true)
				return err
			})
			if err != errSnapshotUnsupported {
				t.Fatal("accepted invalid runtime configuration", err)
			}
		}
	}
	if _, err := q.CaptureSnapshot(ctx, token, 1, "missing image"); err == nil {
		t.Fatal("accepted missing immutable image")
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM executor_snapshots`)
	eqQuery(t, q, "0", `SELECT count(*) FROM podman_target_lineages`)
	mu.Lock()
	localImage = image
	mu.Unlock()
	manual, err := q.CaptureSnapshot(ctx, token, 1, "first")
	if err != nil {
		t.Fatal("capture", err)
	}
	first := manual
	if group && !podman {
		// A deployment between capture and recovery leaves only its verified replacement eligible.
		candidate := strings.Repeat("b", 64)
		owner := fields{"releasetracker.io/managed-by": "fixture", "releasetracker.io/target-id": "demo", "releasetracker.io/schema": "1", "releasetracker.io/deployment-id": "100"}
		execQueue(t, q, `INSERT INTO executor_run_history(id,executor_id,status,started_at,created_at) VALUES(100,1,'success','now','now')`)
		err = q.transaction(ctx, func(tx *sql.Tx) error {
			v, err := q.loadRecoveryInputs(ctx, tx, 1, manual)
			if err != nil {
				return err
			}
			first, err = q.insertEncryptedSnapshot(ctx, tx, 1, 100, "pre_update", "now", "nginx:1", v.snapshot)
			if err != nil {
				return err
			}
			p := v.composePoint
			p["owner"] = owner
			m := p["members"].([]any)[0].(fields)
			m["candidate_id"], m["target"], m["approved_image"] = candidate, "nginx:1", pin
			delete(m, "image_id")
			payload, err := json.Marshal(fields{"executor_id": 1, "config_identity": v.executor.Identity, "docker_compose_submission": p})
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,result,max_retries,attempts,due_at,created_at,updated_at) VALUES(100,'deploy','deployment-mutations','deploy','demo','succeeded',?,json_object('run_id',100,'snapshot_id',?,'mutation_started',json('true'),'mutation_complete',json('true')),0,1,1,1,1)`, string(payload), first)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		delete(containers, original)
		add(candidate, "nginx", "api", 2048, true)
		for k, value := range owner {
			containers[candidate]["Config"].(fields)["Labels"].(fields)[k] = value
		}
		mu.Unlock()
	} else {
		mu.Lock()
		containers[original]["HostConfig"].(fields)["Memory"] = 2048
		mu.Unlock()
	}
	restore := func(id int64, want int) int64 {
		t.Helper()
		p, err := q.PreviewKubeRollback(ctx, token, 1, id, rt.ReadKubeRecovery)
		if err != nil || p.Diff == nil || p.Diff.Fingerprint == nil {
			t.Fatal("preview", id, err)
		}
		job, err := q.SubmitKubeRollback(ctx, token, 1, id, *p.Diff.Fingerprint, rt.ReadKubeRecovery)
		if err != nil {
			t.Fatal("submit", err)
		}
		c := take(t, q, "recover", 1, job.ID)
		if podman {
			err = q.ExecuteClaimedPodmanRecovery(ctx, *c, rt.PreparePodmanRecovery)
		} else {
			err = q.ExecuteClaimedKubeRecovery(ctx, *c, rt.PrepareDockerRecovery)
		}
		if err != nil {
			t.Fatal("execute", id, err)
		}
		mu.Lock()
		defer mu.Unlock()
		live := containers[fmt.Sprintf("%064x", created)]
		if live["Name"] != "nginx" || live["HostConfig"].(fields)["Memory"] != float64(want) || group && containers[peer]["Name"] != "peer" {
			t.Fatal("wrong configuration or changed unbound member")
		}
		var safety int64
		if err = q.db.QueryRow(`SELECT json_extract(result,'$.pre_rollback_snapshot_id') FROM tasks WHERE id=? AND state='succeeded'`, c.ID).Scan(&safety); err != nil {
			t.Fatal(err)
		}
		return safety
	}
	safety := restore(first, 1024)
	restore(safety, 2048)
	restore(manual, 1024)
	if podman {
		eqQuery(t, q, "4", `SELECT generation FROM podman_target_lineages WHERE executor_id=1`)
	}
	if group {
		execQueue(t, q, `UPDATE tasks SET result=json_remove(result,'$.replica_candidate_id') WHERE kind='recover'`)
		if _, err := q.PreviewKubeRollback(ctx, token, 1, manual, rt.ReadKubeRecovery); err == nil {
			t.Fatal("accepted missing recovery receipt")
		}
	}
}
