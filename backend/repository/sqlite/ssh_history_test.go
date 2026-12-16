package sqlite

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/sshruntime"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// A private, password-pinned loopback peer: real SSH/SFTP, no shell or container engine.
func historySSHServer(t *testing.T, q *Queue, command func(string) (string, bool)) {
	t.Helper()
	_, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	signer, e := ssh.NewSignerFromKey(key)
	if e != nil {
		t.Fatal(e)
	}
	password := rand.Text()
	cfg := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		if string(pw) != password {
			return nil, errors.New("unexpected SSH credential")
		}
		return nil, nil
	}}
	cfg.AddHostKey(signer)
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	t.Cleanup(func() { listener.Close(); wg.Wait() })
	wg.Go(func() {
		for {
			conn, e := listener.Accept()
			if e != nil {
				return
			}
			wg.Go(func() {
				defer conn.Close()
				srv, channels, reqs, e := ssh.NewServerConn(conn, cfg)
				if e != nil {
					return
				}
				defer srv.Close()
				go ssh.DiscardRequests(reqs)
				for ch := range channels {
					wg.Go(func() {
						channel, reqs, e := ch.Accept()
						if e != nil {
							return
						}
						defer channel.Close()
						r := <-reqs
						var msg struct{ Command string }
						if r == nil || ssh.Unmarshal(r.Payload, &msg) != nil {
							return
						}
						if r.Type == "subsystem" && msg.Command == "sftp" {
							r.Reply(true, nil)
							server, err := sftp.NewServer(channel)
							if err == nil {
								defer server.Close()
								_ = server.Serve()
							}
							return
						}
						if r.Type != "exec" {
							r.Reply(false, nil)
							return
						}
						r.Reply(true, nil)
						out, ok := command(msg.Command)
						io.WriteString(channel, out)
						var status uint32
						if !ok {
							status = 1
						}
						channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
					})
				}
			})
		}
	})
	pin := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	execQueue(t, q, `UPDATE credentials SET secrets=json_set(secrets,'$.password',?) WHERE id=50`, password)
	execQueue(t, q, `UPDATE deployment_environments SET config=json_object('host','127.0.0.1','port',?,'username','fixture','host_key',?) WHERE id=50`, listener.Addr().(*net.TCPAddr).Port, pin)
}

func TestSSHHistoryRecovery(t *testing.T) {
	for _, mode := range []string{"success", "uncertain", "changed", "moved-after-lock"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			q, owner := sshOwnerFixture(t)
			token := fixtureApprover(t, q)
			dir := t.TempDir()
			owner.Directory = dir
			execQueue(t, q, `UPDATE executors SET target_ref=json_set(target_ref,'$.working_dir',?) WHERE id=20`, dir)
			execQueue(t, q, `UPDATE ssh_compose_ownership SET working_dir=? WHERE executor_id=20`, dir)
			file := filepath.Join(dir, "compose.yaml")
			body := "services:\n  selected:\n    image: nginx:1\n  peer:\n    image: haproxy:3\n    environment: {PRIVATE: hidden-value}\n"
			write := func(s string) {
				t.Helper()
				if e := os.WriteFile(file, []byte(s), 0600); e != nil {
					t.Fatal(e)
				}
			}
			write(body)
			var current, up atomic.Int32
			current.Store(1)
			imageID := func(version int32) string { return "sha256:" + strings.Repeat(fmt.Sprint(version), 64) }
			id := strings.Repeat("d", 64)
			historySSHServer(t, q, func(cmd string) (string, bool) {
				switch {
				case cmd == "docker info --format '{{json .}}'":
					return `{"ID":"isolated-daemon"}`, true
				case cmd == "mkdir -m 700 -- '"+owner.LockPath()+"'":
					return "", os.Mkdir(owner.LockPath(), 0700) == nil
				case strings.HasSuffix(cmd, " && env -0"):
					return "", true
				case strings.HasSuffix(cmd, " 'config'"):
					_, tail, _ := strings.Cut(cmd, "'-f' '")
					name, _, _ := strings.Cut(tail, "'")
					if name != file && filepath.Dir(name) != owner.LockPath() {
						return "", false
					}
					b, e := os.ReadFile(name)
					return string(b), e == nil
				case strings.Contains(cmd, "'ps' '--all'") && strings.Contains(cmd, "compose.service=selected'"):
					return id, true
				case strings.HasSuffix(cmd, "'inspect' '"+id+"'"):
					v := current.Load()
					return fmt.Sprintf(`[{"Id":%q,"Image":%q,"Config":{"Image":"nginx:%d","Labels":{"com.docker.compose.project":"app","com.docker.compose.service":"selected"}},"State":{"Running":true,"Status":"running"}}]`, id, imageID(v), v), true
				case strings.HasSuffix(cmd, "'{{.Id}}' 'nginx:1'"):
					if _, err := os.Stat(owner.LockPath()); mode == "moved-after-lock" && err == nil {
						return imageID(3), true
					}
					return imageID(1), true
				case strings.HasSuffix(cmd, "'{{.Id}}' 'nginx:2'"):
					return imageID(2), true
				case strings.HasSuffix(cmd, "'up' '--help'"):
					return "--no-deps --no-build --force-recreate --pull never", true
				case strings.HasSuffix(cmd, "'up' '-d' '--no-deps' '--no-build' '--force-recreate' '--pull' 'never' 'selected'"):
					up.Add(1)
					current.Store(1)
					return "", mode != "uncertain"
				}
				t.Errorf("unexpected SSH operation: %s", cmd)
				return "", false
			})
			snapshot, e := q.CaptureSnapshot(ctx, token, 20, "history test")
			if e != nil {
				t.Fatal("manual capture", e)
			}
			eqQuery(t, q, "1", `SELECT count(*) FROM executor_snapshots WHERE id=? AND trigger='manual' AND locked=0 AND executor_run_id IS NULL AND json_extract(snapshot_data,'$.kind')='ssh_compose_encrypted_v1' AND instr(snapshot_data,'nginx')=0`, snapshot)
			if e := os.Mkdir(owner.LockPath(), 0700); e != nil {
				t.Fatal("capture left a lock", e)
			}
			if _, e = q.CaptureSnapshot(ctx, token, 20, ""); e == nil {
				t.Fatal("captured an already locked project")
			}
			if e = os.Remove(owner.LockPath()); e != nil {
				t.Fatal(e)
			}
			current.Store(2)
			newBody := strings.Replace(body, "nginx:1", "nginx:2", 1)
			write(newBody)
			preview, e := q.PreviewKubeSnapshot(ctx, token, 20, &snapshot, true, sshruntime.ReadHistoryRecovery)
			if e != nil || preview.Diff == nil || preview.Diff.Fingerprint == nil || len(preview.Diff.Lines) != 2 {
				t.Fatal("review", e, preview)
			}
			b, _ := json.Marshal(preview)
			if strings.Contains(string(b), "hidden-value") || strings.Contains(string(b), "peer") {
				t.Fatal("private or unbound data in public diff")
			}
			r, e := q.SubmitKubeRollback(ctx, token, 20, snapshot, *preview.Diff.Fingerprint, sshruntime.ReadHistoryRecovery)
			if e != nil {
				t.Fatal("submit", e)
			}
			claim := take(t, q, "recover", 1, r.ID)
			if mode == "changed" {
				write(newBody + "# changed after review\n")
			}
			e = q.ExecuteClaimedKubeRecovery(ctx, *claim, sshruntime.PrepareHistoryRecovery)
			if mode == "changed" {
				if !errors.Is(e, recovery.ErrReview) || up.Load() != 0 {
					t.Fatal("stale review allowed", e)
				}
				eqQuery(t, q, "0", `SELECT count(*) FROM executor_snapshots WHERE trigger='pre_rollback'`)
				return
			}
			if mode == "moved-after-lock" {
				after, err := os.ReadFile(file)
				if e == nil || up.Load() != 0 || err != nil || string(after) != newBody {
					t.Fatal("wrote after the target tag moved", e, err)
				}
				eqQuery(t, q, "1", `SELECT locked FROM executor_snapshots WHERE trigger='pre_rollback'`)
				return
			}
			if up.Load() != 1 {
				t.Fatal("expected one scoped recreate", up.Load(), e)
			}
			after, _ := os.ReadFile(file)
			if string(after) != strings.Replace(body, "nginx:1", `"nginx:1"`, 1) {
				t.Fatal("incorrect scoped file change")
			}
			var safety int64
			if err := q.db.QueryRow(`SELECT id FROM executor_snapshots WHERE trigger='pre_rollback'`).Scan(&safety); err != nil {
				t.Fatal(err)
			}
			_, lockErr := os.Stat(owner.LockPath())
			if mode == "uncertain" {
				if e == nil || lockErr != nil {
					t.Fatal("lost uncertain write or lock", e, lockErr)
				}
				eqQuery(t, q, "1", `SELECT locked FROM executor_snapshots WHERE id=?`, safety)
				if _, err := q.PreviewKubeRollback(ctx, token, 20, safety, sshruntime.ReadHistoryRecovery); err == nil {
					t.Fatal("locked snapshot allowed historical rollback")
				}
				unlock, err := q.EnqueueSSHRecovery(ctx, 20, safety, "verify_and_unlock")
				if err != nil {
					t.Fatal("enqueue reconciliation", err)
				}
				check := take(t, q, "recover", 1, unlock["task_id"].(int64))
				if err = q.ExecuteClaimedSSHRecovery(ctx, *check, sshruntime.ApplyOwnedRecovery); err != nil {
					t.Fatal("reconcile after lost up acknowledgement", err)
				}
				eqQuery(t, q, "0", `SELECT locked FROM executor_snapshots WHERE id=?`, safety)
				if _, err := os.Stat(owner.LockPath()); !errors.Is(err, os.ErrNotExist) || up.Load() != 1 {
					t.Fatal("reconciliation repeated the write or retained the lock", err)
				}
				return
			}
			if e != nil || !errors.Is(lockErr, os.ErrNotExist) {
				t.Fatal("recovery failed", e, lockErr)
			}
			eqQuery(t, q, "succeeded", `SELECT state FROM tasks WHERE id=?`, r.ID)
			eqQuery(t, q, "0", `SELECT locked FROM executor_snapshots WHERE id=?`, safety)
			if _, e = q.PreviewKubeRollback(ctx, token, 20, safety, sshruntime.ReadHistoryRecovery); e != nil {
				t.Fatal("safety snapshot not reusable", e)
			}
		})
	}
}
