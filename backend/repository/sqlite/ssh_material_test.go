package sqlite

import (
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"testing"
)

func TestPinnedSSHMaterial(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	execQueue(t, q, `INSERT INTO credentials(id,name,type,token,secrets,created_at,updated_at) VALUES(50,'target','ssh','','{"auth_method":"password","password":"target"}','now','now'),(51,'jump','ssh','','{"auth_method":"password","password":"jump"}','now','now'); INSERT INTO deployment_environments(id,name,type,config,credential_id,created_at,updated_at) VALUES(50,'target','ssh','{"proxy_connection_id":51}',50,'now','now'),(51,'jump','ssh','{"allow_proxy":true}',51,'now','now')`)
	m, p, e := q.SSHMaterial(ctx, 50)
	if e != nil || p == nil || m.Secrets["password"] != "target" || p.Secrets["password"] != "jump" {
		t.Fatal("mixed or missing bound credential", e)
	}
	execQueue(t, q, `UPDATE credentials SET secrets='{"auth_method":"password","password":"rotated"}' WHERE id=51`)
	_, p, e = q.SSHMaterial(ctx, 50)
	if e != nil || p == nil || p.Secrets["password"] != "rotated" {
		t.Fatal("stale proxy credential")
	}
	execQueue(t, q, `UPDATE deployment_environments SET enabled=0 WHERE id=51`)
	m, p, e = q.SSHMaterial(ctx, 50)
	if e != deployenv.ErrDisabled || p != nil || m.Secrets != nil {
		t.Fatal("disabled proxy fell back to direct", e)
	}
	execQueue(t, q, `UPDATE deployment_environments SET enabled=1,config='{"allow_proxy":true,"proxy_connection_id":50}' WHERE id=51`)
	m, p, e = q.SSHMaterial(ctx, 50)
	if e == nil || p != nil || m.Secrets != nil {
		t.Fatal("accepted proxy chain")
	}
}
