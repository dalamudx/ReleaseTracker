package sqlite

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	rt "github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
)

const stackProject = "rt-owned-stack"

var (
	stackOldID  = "sha256:" + strings.Repeat("a", 64)
	stackNewID  = "sha256:" + strings.Repeat("b", 64)
	stackOldPin = "nginx@sha256:" + strings.Repeat("c", 64)
	stackNewPin = "nginx@sha256:" + strings.Repeat("d", 64)
)

// A private Portainer proxy fixture. Only an explicitly fully bound fixture permits a Stack PUT.
type snapshotStack struct {
	sync.Mutex
	t          *testing.T
	file       string
	containers map[string]fields
	aliases    map[string]string
	creates    int
	puts       int
	full       bool
}

func stackFixtureID(n int) string { return fmt.Sprintf("%064x", n) }

func (s *snapshotStack) member(n int, service string, slot int, image, iid string, owner fields) {
	id := stackFixtureID(n)
	labels := fields{"com.docker.compose.project": stackProject, "com.docker.compose.service": service, "com.docker.compose.container-number": strconv.Itoa(slot), "com.docker.compose.image": iid}
	maps.Copy(labels, owner)
	s.containers[id] = fields{
		"Id": id, "Name": fmt.Sprintf("/%s-%d", service, slot), "Image": iid, "RestartCount": 0,
		"State":           fields{"StartedAt": "start-" + id, "Running": true, "Status": "running"},
		"Config":          fields{"Image": image, "Labels": labels, "Env": []any{"PRIVATE=fixture-secret"}},
		"HostConfig":      fields{"Privileged": false, "AutoRemove": false, "NetworkMode": "fixture"},
		"NetworkSettings": fields{"Networks": fields{"fixture": fields{"NetworkID": "network-id", "Aliases": []any{service}}}},
	}
}

func (s *snapshotStack) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	s.Lock()
	defer s.Unlock()
	path := strings.TrimPrefix(req.URL.Path, "/api/endpoints/1/docker/")
	write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	if req.Header.Get("X-API-Key") != "fixture" {
		s.t.Error("missing Portainer key")
	}
	switch req.Method {
	case "GET":
		switch {
		case path == "/api/stacks/2":
			write(fields{"Id": 2, "EndpointId": 1, "Name": stackProject, "Type": 2})
		case path == "/api/stacks/2/file":
			write(fields{"StackFileContent": s.file})
		case path == "info":
			write(fields{"ID": "engine"})
		case path == "containers/json":
			var rows []fields
			for id := range s.containers {
				rows = append(rows, fields{"Id": id})
			}
			write(rows)
		case strings.HasPrefix(path, "containers/"):
			write(s.containers[strings.Split(path, "/")[1]])
		case strings.HasPrefix(path, "images/"):
			alias := strings.TrimSuffix(strings.TrimPrefix(path, "images/"), "/json")
			iid := s.aliases[alias]
			pin := stackOldPin
			if iid == stackNewID {
				pin = stackNewPin
			}
			write(fields{"Id": iid, "RepoDigests": []any{pin}})
		default:
			s.t.Error("unexpected Portainer read", path)
		}
		return
	case "PUT":
		var body fields
		if s.full && path == "/api/stacks/2" && json.NewDecoder(req.Body).Decode(&body) == nil && body["pullImage"] == false && body["repullImageAndRedeploy"] == false {
			s.puts++
			s.file = str(body["stackFileContent"])
			image := "nginx:1"
			if strings.Contains(s.file, "nginx:2") {
				image = "nginx:2"
			}
			s.member(1, "api", 1, image, s.aliases[image], nil)
			return
		}
	case "POST", "DELETE":
		if path == "containers/create" {
			var body fields
			if json.NewDecoder(req.Body).Decode(&body) != nil || body["Labels"].(fields)["com.docker.compose.service"] != "api" {
				s.t.Error("unbound create")
				return
			}
			s.creates++
			id := stackFixtureID(100 + s.creates)
			cfg := maps.Clone(body)
			delete(cfg, "HostConfig")
			delete(cfg, "NetworkingConfig")
			s.containers[id] = fields{"Id": id, "Config": cfg, "Image": s.aliases[str(body["Image"])], "HostConfig": fields{"Privileged": false, "AutoRemove": false, "NetworkMode": "fixture"}, "NetworkSettings": fields{"Networks": fields{"fixture": fields{"NetworkID": "network-id", "Aliases": []any{"api"}}}}, "State": fields{"Status": "created"}}
			w.WriteHeader(201)
			write(fields{"Id": id})
			return
		}
		parts := strings.Split(path, "/")
		if len(parts) >= 2 && parts[0] == "containers" && parts[1] != stackFixtureID(50) {
			id := parts[1]
			v := s.containers[id]
			switch {
			case req.Method == "DELETE":
				delete(s.containers, id)
			case parts[2] == "rename":
				v["Name"] = "/" + req.URL.Query().Get("name")
			case parts[2] == "stop":
				v["State"] = fields{"Running": false}
			case parts[2] == "start":
				v["State"] = fields{"Running": true, "Status": "running", "StartedAt": "start-" + id}
			default:
				s.t.Error("unexpected mutation", path)
			}
			w.WriteHeader(204)
			return
		}
	}
	s.t.Error("unexpected or unbound write", req.Method, path)
	w.WriteHeader(403)
}

func newSnapshotStack(t *testing.T, count int, full bool) (*snapshotStack, *Queue, string, int64) {
	s := &snapshotStack{t: t, full: full, file: fmt.Sprintf("services: {api: {image: 'nginx:1', scale: %d}, worker: {image: 'nginx:1'}}", count), containers: map[string]fields{}, aliases: map[string]string{stackOldID: stackOldID, stackNewID: stackNewID, stackOldPin: stackOldID, stackNewPin: stackNewID, "nginx:1": stackOldID, "nginx:2": stackNewID}}
	for n := 1; n <= count; n++ {
		s.member(n, "api", n, "nginx:1", stackOldID, nil)
	}
	s.member(50, "worker", 1, "nginx:1", stackOldID, nil)
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)
	q, token, task := boundStackTask(t, server.URL, "fixture", 1, 2)
	if full {
		execQueue(t, q, `INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(1,'worker',10,'stable','now','now')`)
	}
	return s, q, token, task
}

func restoreStackPoint(t *testing.T, q *Queue, token string, id int64) int64 {
	t.Helper()
	ctx := t.Context()
	preview, err := q.PreviewKubeRollback(ctx, token, 1, id, rt.ReadKubeRecovery)
	if err != nil || !preview.Valid || preview.Diff == nil || preview.Diff.Fingerprint == nil {
		t.Fatalf("snapshot %d: preview: %v", id, err)
	}
	r, err := q.SubmitKubeRollback(ctx, token, 1, id, *preview.Diff.Fingerprint, rt.ReadKubeRecovery)
	if err != nil {
		t.Fatal("submit", err)
	}
	claim := take(t, q, "recover", 1, r.ID)
	if err = q.ExecuteClaimedKubeRecovery(ctx, *claim, rt.PrepareStackRecovery); err != nil {
		t.Fatal("recover", err)
	}
	var safety int64
	if err = q.db.QueryRow(`SELECT json_extract(result,'$.pre_rollback_snapshot_id') FROM tasks WHERE id=? AND state='succeeded'`, r.ID).Scan(&safety); err != nil {
		t.Fatal(err)
	}
	return safety
}

func TestPortainerReplicaSnapshotChain(t *testing.T) {
	for _, count := range []int{1, 2} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			ctx := t.Context()
			s, q, token, task := newSnapshotStack(t, count, false)
			manual, err := q.CaptureSnapshot(ctx, token, 1, "before deployment")
			if err != nil {
				t.Fatal("manual", err)
			}
			snap, err := q.recoverySnapshot(ctx, q.db.QueryRowContext, 1, manual)
			if err != nil || snap["image_at_capture"] != stackOldPin || snap["stack_type"] != "standalone_replica" {
				t.Fatal("manual capture does not preserve the bound service and digest", err)
			}
			if _, err = q.PreviewKubeRollback(ctx, token, 1, manual, rt.ReadKubeRecovery); err != nil {
				t.Fatal("first review", err)
			}
			// Simulate a completed deployment with the queue's real candidate receipt shape.
			owner := fields{"releasetracker.io/managed-by": "installation", "releasetracker.io/target-id": "target", "releasetracker.io/schema": "1", "releasetracker.io/deployment-id": "1"}
			intent := fields{"service": "api", "declared_image": "nginx:1", "approved_image": stackNewPin, "engine_id": "engine"}
			point := fields{"replica_intent": intent, "owner": owner}
			var members, ids []any
			s.Lock()
			for n := 1; n <= count; n++ {
				delete(s.containers, stackFixtureID(n))
				s.member(10+n, "api", n, stackNewPin, stackNewID, owner)
				members = append(members, fields{"replica": strconv.Itoa(n), "previous_container_id": stackFixtureID(n), "previous_image_id": stackOldID})
				ids = append(ids, stackFixtureID(10+n))
			}
			s.Unlock()
			if count == 1 {
				maps.Copy(intent, members[0].(fields))
				point["candidate_id"] = ids[0]
			} else {
				intent["members"], point["candidate_ids"] = members, ids
			}
			raw, _ := json.Marshal(point)
			execQueue(t, q, `INSERT INTO executor_run_history(id,executor_id,started_at,status,created_at) VALUES(1,1,'now','success','now')`)
			var before int64
			delete(snap, "replica_origin")
			if err = q.transaction(ctx, func(tx *sql.Tx) error {
				before, err = q.insertEncryptedSnapshot(ctx, tx, 1, 1, "pre_update", "now", stackOldPin, snap)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			execQueue(t, q, `UPDATE tasks SET state='succeeded',payload=json_set(payload,'$.stack_submission',json(?)),result=json_object('mutation_started',json('true'),'snapshot_id',?,'run_id',1) WHERE id=?`, string(raw), before, task)
			after, err := q.CaptureSnapshot(ctx, token, 1, "after deployment")
			if err != nil {
				t.Fatal("capture managed replicas", err)
			}
			check := func(image string, creates int) {
				t.Helper()
				s.Lock()
				defer s.Unlock()
				if s.creates != count*creates || s.puts != 0 || len(s.containers) != count+1 || s.containers[stackFixtureID(50)]["Image"] != stackOldID {
					t.Fatal("wrong write scope or member count")
				}
				for id, v := range s.containers {
					if id != stackFixtureID(50) && v["Config"].(fields)["Image"] != image {
						t.Fatal("incorrect immutable target", image)
					}
				}
			}
			// A replacement with the same Compose slot, name and image is not the recorded candidate.
			s.Lock()
			first := s.containers[stackFixtureID(11)]
			delete(s.containers, stackFixtureID(11))
			s.member(91, "api", 1, stackNewPin, stackNewID, owner)
			s.Unlock()
			if _, err = q.PreviewKubeRollback(ctx, token, 1, before, rt.ReadKubeRecovery); err == nil {
				t.Fatal("accepted a replacement by name")
			}
			s.Lock()
			delete(s.containers, stackFixtureID(91))
			s.containers[stackFixtureID(11)] = first
			s.aliases[stackOldPin] = stackNewID
			s.Unlock()
			if _, err = q.PreviewKubeRollback(ctx, token, 1, before, rt.ReadKubeRecovery); err == nil {
				t.Fatal("accepted a digest alias for a different image")
			}
			s.Lock()
			s.aliases[stackOldPin] = stackOldID
			s.Unlock()
			safety := restoreStackPoint(t, q, token, before)
			check(stackOldPin, 1)
			if _, err := q.CaptureSnapshot(ctx, token, 1, "after recovery"); err != nil {
				t.Fatal("capture restored replicas", err)
			}
			undo := restoreStackPoint(t, q, token, safety)
			check(stackNewPin, 2)
			restoreStackPoint(t, q, token, manual)
			check(stackOldPin, 3)
			restoreStackPoint(t, q, token, after)
			check(stackNewPin, 4)
			restoreStackPoint(t, q, token, undo)
			check(stackOldPin, 5)
			eqQuery(t, q, "0", `SELECT count(*) FROM tasks WHERE result LIKE '%fixture-secret%'`)
			eqQuery(t, q, "0", `SELECT count(*) FROM executor_snapshots WHERE snapshot_data LIKE '%fixture-secret%'`)
			// A successful later write cannot repair a missing link in the ID chain.
			execQueue(t, q, `UPDATE tasks SET result=json_set(result,'$.recovery_outcome','failed') WHERE id=(SELECT min(id) FROM tasks WHERE kind='recover')`)
			if _, err = q.PreviewKubeRollback(ctx, token, 1, manual, rt.ReadKubeRecovery); err == nil {
				t.Fatal("accepted a failed intermediate recovery")
			}
			execQueue(t, q, `UPDATE tasks SET result=json_set(result,'$.recovery_outcome','succeeded') WHERE id=(SELECT min(id) FROM tasks WHERE kind='recover')`)
			execQueue(t, q, `UPDATE tasks SET result=json_set(result,'$.stack_restore.image_id','bad') WHERE kind='recover' AND id=(SELECT max(id) FROM tasks)`)
			if _, err = q.PreviewKubeRollback(ctx, token, 1, manual, rt.ReadKubeRecovery); err == nil {
				t.Fatal("accepted inconsistent recovery image")
			}
		})
	}
}

func TestPortainerFullStackManualSnapshot(t *testing.T) {
	s, q, token, _ := newSnapshotStack(t, 1, true)
	ctx := t.Context()
	id, err := q.CaptureSnapshot(ctx, token, 1, "initial")
	if err != nil {
		t.Fatal(err)
	}
	s.Lock()
	s.file = strings.Replace(s.file, "nginx:1", "nginx:2", 1)
	s.member(1, "api", 1, "nginx:2", stackNewID, nil)
	s.Unlock()
	execQueue(t, q, `DELETE FROM executor_service_bindings WHERE service='worker'`)
	if _, err = q.PreviewKubeRollback(ctx, token, 1, id, rt.ReadKubeRecovery); err == nil {
		t.Fatal("partial binding authorized a full Stack restore")
	}
	execQueue(t, q, `INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(1,'worker',10,'stable','now','now')`)
	safety := restoreStackPoint(t, q, token, id)
	restoreStackPoint(t, q, token, safety)
	s.Lock()
	defer s.Unlock()
	if s.puts != 2 || s.containers[stackFixtureID(1)]["Image"] != stackNewID {
		t.Fatal("safety snapshot did not restore full Stack")
	}
}
