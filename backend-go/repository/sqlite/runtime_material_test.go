package sqlite

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleasedRuntimeMaterial(t *testing.T) {
	dir := os.Getenv("RT_MATERIAL_DB")
	if dir == "" {
		t.Skip("requires released runtime-material oracle")
	}
	var cases []struct {
		ID                       int64
		Kind, Issue, Fingerprint string
		Credential               *int64
	}
	b, e := os.ReadFile(filepath.Join(dir, "cases.json"))
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(b, &cases); e != nil || len(cases) != 10 {
		t.Fatal(len(cases), e)
	}
	q, e := OpenQueue(t.Context(), dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	for _, c := range cases {
		m, e := q.RuntimeMaterial(t.Context(), c.ID)
		if c.Issue != "" {
			if e == nil || e.Error() != c.Issue || m.Config != nil || m.Secrets != nil {
				t.Fatal(c.ID, "unexpected error or leaked material")
			}
			continue
		}
		if e != nil || c.ID != m.ID || c.Kind != m.Kind {
			t.Fatal(c.ID, e)
		}
		key, e := m.Fingerprint()
		if e != nil || hex.EncodeToString(key[:]) != c.Fingerprint {
			t.Fatal(c.ID, "fingerprint differs from release", e)
		}
		public, e := json.Marshal(m)
		if e != nil || strings.Contains(string(public), "fixture-") || strings.Contains(fmt.Sprintf("%+v %#v", m, m), "fixture-") {
			t.Fatal("secret exposed")
		}
		var output strings.Builder
		slog.New(slog.NewJSONHandler(&output, nil)).Info("test", "runtime", m)
		if strings.Contains(output.String(), "fixture-") {
			t.Fatal("secret logged")
		}
	}
}
func TestRuntimeMaterialRotation(t *testing.T) {
	ctx := t.Context()
	q, _ := newTestQueue(t)
	execQueue(t, q, `INSERT INTO runtime_connections(id,name,type,enabled,config,secrets,credential_id,created_at,updated_at) VALUES(4,'unused','portainer',1,'{"endpoint_id":2,"base_url":"https://fixture.invalid"}','{"password":"fixture-old"}',99,'now','now');INSERT INTO credentials(id,name,type,token,secrets,created_at,updated_at) VALUES(99,'bound','portainer_runtime','unused','{"token":"fixture-one"}','now','now')`)
	read := func(ctx context.Context) ([32]byte, error) {
		m, e := q.RuntimeMaterial(ctx, 4)
		if e != nil {
			return [32]byte{}, e
		}
		if m.Secrets["password"] != nil {
			t.Fatal("inline fallback")
		}
		return m.Fingerprint()
	}
	a, e := read(ctx)
	if e != nil {
		t.Fatal(e)
	}
	execQueue(t, q, `UPDATE credentials SET secrets='{"token":"fixture-two"}' WHERE id=99`)
	b, e := read(ctx)
	if e != nil || a == b {
		t.Fatal("rotated auth did not retire fingerprint", e)
	}
	execQueue(t, q, `UPDATE credentials SET secrets='{"token":"gAAAAAinvalid"}' WHERE id=99`)
	if _, e := read(ctx); !errors.Is(e, runtimeconn.ErrMaterial) {
		t.Fatal("invalid ciphertext", e)
	}
	execQueue(t, q, `DELETE FROM credentials WHERE id=99`)
	if _, e := read(ctx); !errors.Is(e, runtimeconn.ErrMissingCredential) {
		t.Fatal(e)
	}
	execQueue(t, q, `UPDATE runtime_connections SET enabled=0 WHERE id=4`)
	if _, e := read(ctx); !errors.Is(e, runtimeconn.ErrDisabled) {
		t.Fatal(e)
	}
	if _, e = q.RuntimeMaterial(ctx, 200); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal(e)
	}
}
