package sqlite

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/credentials"
	uc "github.com/dalamudx/ReleaseTracker/backend/usecase/trackermgmt"
)

func TestRepositoryAddressBinding(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'app','2026-01-01T00:00:00','2026-01-01T00:00:00')`)
	id, err := q.CreateCredential(ctx, credentials.Credential{Name: "office", Type: "gitlab", Token: "secret-value", Secrets: fields{"instance": "https://GIT.example.org:8443/tools/", "registry": "images.example.org:444"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		kind, config string
		allowed      bool
	}{
		{"gitlab", `{"project":"group/app","instance":"https://git.example.org:8443/other"}`, false},
		{"gitlab", `{"project":"group/app","instance":"https://git.example.org/tools"}`, false},
		{"container", `{"image":"a/b","registry":"git.example.org:8443"}`, false},
		{"container", `{"image":"a/b","registry":"images.example.org:444"}`, true},
		{"gitlab", `{"project":"group/app","instance":"https://git.example.org:8443/tools"}`, true},
	} {
		raw := fmt.Sprintf(`{"name":"app","primary_changelog_source_key":"repo","sources":[{"source_key":"repo","source_type":%q,"source_config":%s,"credential_name":"office"}]}`, tc.kind, tc.config)
		cfg, err := uc.ParseConfig([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		_, preview := q.PreviewDiscoverySource(ctx, cfg)
		saved := saveSourceConfig(t, q, "app", raw)
		if (preview == nil) != tc.allowed || (saved == nil) != tc.allowed {
			t.Fatalf("%v preview=%v save=%v", tc, preview, saved)
		}
	}
	token := "new-value"
	if _, err := q.UpdateCredential(ctx, id, credentials.UpdatePatch{HasToken: true, Token: &token, HasSecrets: true, Secrets: fields{"instance": "https://other.example.org"}}); err == nil {
		t.Fatal("accepted conflicting address")
	}
	directory, err := q.RepositoryDirectory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(directory)
	if strings.Contains(string(data), "secret") || !strings.Contains(string(data), `"instance":"https://git.example.org:8443/tools"`) || !strings.Contains(string(data), `"count":1`) {
		t.Fatal("directory has incorrect or sensitive fields")
	}
	var sid int64
	if err := q.db.QueryRow(`SELECT id FROM aggregate_tracker_sources WHERE aggregate_tracker_id=71`).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	execQueue(t, q, `UPDATE aggregate_tracker_sources SET source_config=json_set(source_config,'$.instance','https://different.example.org') WHERE id=?`, sid)
	if _, err := q.DiscoverySource(ctx, sid); err == nil {
		t.Fatal("accepted drift at fetch")
	}
}

func TestRepositoryGitLabAddressChange(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	id, err := q.CreateCredential(ctx, credentials.Credential{Name: "team", Type: "gitlab", Token: "before", Secrets: fields{"instance": "https://team.test", "registry": "registry.team.test"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, patch := range []fields{{"instance": ""}, {"registry": "other.test"}, {"instance": "https://other.test"}} {
		if _, err = q.UpdateCredential(ctx, id, credentials.UpdatePatch{HasSecrets: true, Secrets: patch}); err == nil {
			t.Fatal("accepted address change", patch)
		}
	}
	token := "after"
	if _, err = q.UpdateCredential(ctx, id, credentials.UpdatePatch{HasToken: true, Token: &token, HasSecrets: true, Secrets: fields{"instance": "https://other.test"}}); err != nil {
		t.Fatal(err)
	}
	c, err := q.GetCredential(ctx, id)
	if err != nil || c.Secrets["registry"] != nil || c.Token != token || c.Secrets["token"] != token {
		t.Fatal("stale registry or token", err)
	}
}

func TestRepositoryDirectory(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	for _, bad := range []string{"https://user@example.org", "https://example.org?secret", "http://example.org", "https://example.org:65536", "https://example.org/a/../b"} {
		if _, err := q.CreateCredential(ctx, credentials.Credential{Name: "bad", Type: "helm", Secrets: fields{"instance": bad}}); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	for _, tc := range []struct{ kind, source, base, wrong string }{
		{"docker", "container", "harbor.local:5000", "harbor.local"}, {"helm", "helm", "https://charts.local/team", "https://charts.local"}, {"forgejo", "gitea", "https://forge.local/git", "https://forge.local"},
	} {
		id, err := q.CreateCredential(ctx, credentials.Credential{Name: tc.kind, Type: tc.kind, Secrets: fields{"username": "client", "password": "password-value"}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = q.UpdateCredential(ctx, id, credentials.UpdatePatch{HasSecrets: true, Secrets: fields{"instance": tc.base}}); err != nil {
			t.Fatal(err)
		}
		c, err := q.GetCredential(ctx, id)
		if err != nil || c.Secrets["password"] != "password-value" || c.Secrets["username"] != "client" {
			t.Fatal("lost legacy secrets", err)
		}
		var encrypted string
		if err = q.db.QueryRow(`SELECT secrets FROM credentials WHERE id=?`, id).Scan(&encrypted); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(encrypted, tc.base) || q.checkSourceCredential(tc.source, tc.base, tc.kind, encrypted) != nil || q.checkSourceCredential(tc.source, tc.wrong, tc.kind, encrypted) == nil {
			t.Fatal(tc)
		}
	}
}
