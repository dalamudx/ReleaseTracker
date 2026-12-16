package sqlite

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/selection"
	"github.com/dalamudx/ReleaseTracker/backend/domain/trackermgmt"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/credentials"
	uc "github.com/dalamudx/ReleaseTracker/backend/usecase/trackermgmt"
)

func TestEnterpriseSourceCredential(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	const base = "https://git.example.org:8443"
	id, err := q.CreateCredential(ctx, credentials.Credential{Name: "enterprise", Type: "github_enterprise", Token: "private-fixture", Secrets: fields{"instance": "https://GIT.example.org:8443/"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = q.CreateCredential(ctx, credentials.Credential{Name: "cloud", Type: "github", Token: "cloud-fixture"}); err != nil {
		t.Fatal(err)
	}
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'app','2026-01-01T00:00:00','2026-01-01T00:00:00')`)
	const body = `{"name":"app","primary_changelog_source_key":"git","sources":[{"source_key":"git","source_type":"github","source_config":{"repo":"org/repo","instance":%q},"credential_name":%q}]}`
	for _, c := range []struct {
		instance, name string
		accept         bool
	}{
		{base, "cloud", false}, {"https://github.com", "enterprise", false}, {"https://git.example.org", "enterprise", false}, {base, "enterprise", true},
	} {
		raw := fmt.Sprintf(body, c.instance, c.name)
		cfg, err := uc.ParseConfig([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		_, preview := q.PreviewDiscoverySource(ctx, cfg)
		saved := saveSourceConfig(t, q, "app", raw)
		if (preview == nil) != c.accept || (saved == nil) != c.accept {
			t.Fatalf("%v: preview=%v save=%v", c, preview, saved)
		}
	}
	var sid int64
	if err := q.db.QueryRow(`SELECT id FROM aggregate_tracker_sources WHERE aggregate_tracker_id=71`).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	if _, err := q.UpdateCredential(ctx, id, credentials.UpdatePatch{HasSecrets: true, Secrets: fields{"instance": "https://different.example"}}); err == nil {
		t.Fatal("reused an existing token at another origin")
	}
	rotated := "rotated-fixture"
	if _, err = q.UpdateCredential(ctx, id, credentials.UpdatePatch{HasToken: true, Token: &rotated}); err != nil {
		t.Fatal(err)
	}
	s, err := q.DiscoverySource(ctx, sid)
	if err != nil || s.Credential == nil || s.Credential.Token != rotated || s.Instance != base {
		t.Fatal("credential rotation lost instance binding", err)
	}
	execQueue(t, q, `UPDATE aggregate_tracker_sources SET source_config=json_set(source_config,'$.instance','https://other.example') WHERE id=?`, sid)
	if _, err = q.DiscoverySource(ctx, sid); err == nil {
		t.Fatal("instance drift was accepted at fetch time")
	}
}

func TestGitSourceModes(t *testing.T) {
	q, _ := newTestQueue(t)
	for _, kind := range []string{"github", "gitlab", "gitea", "forgejo", "gitee", "gitcode", "cnb"} {
		field := "repo"
		if kind == "gitlab" {
			field = "project"
		}
		for _, mode := range []string{"tags", "release_first", "releases", ""} {
			strategy := ""
			if mode != "" {
				strategy = `,"git_mode":"` + mode + `"`
			}
			body := fmt.Sprintf(`{"name":"app","primary_changelog_source_key":"git","release_notes":{"source":"custom_changelog","changelog_source_key":"git","path_template":"CHANGELOG.md"},"sources":[{"source_key":"git","source_type":%q,"source_config":{%q:"org/repo","fallback_tags":true%s}}]}`, kind, field, strategy)
			cfg, err := uc.ParseConfig([]byte(body))
			if err != nil {
				t.Fatal(err)
			}
			s, err := q.PreviewDiscoverySource(t.Context(), cfg)
			if err != nil || s.Kind != kind || s.TagsOnly != (mode == "tags") || s.FallbackTags != (mode == "" || mode == "release_first") {
				t.Fatalf("%s mode=%q: %v", kind, mode, err)
			}
		}
	}
}

func TestSwitchForge(t *testing.T) {
	q, _ := newTestQueue(t)
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'app','2026-01-01T00:00:00','2026-01-01T00:00:00');
	INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,source_config,created_at,updated_at) VALUES(10,71,'git','gitea','{"repo":"org/repo","instance":"https://codeberg.org/"}','2026-01-01T00:00:00','2026-01-01T00:00:00');
	INSERT INTO source_fetch_runs(id,tracker_source_id,trigger_mode,status,started_at,created_at) VALUES(30,10,'manual','success','2026-01-01T00:00:00','2026-01-01T00:00:00');
	INSERT INTO source_release_history(id,tracker_source_id,first_source_fetch_run_id,source_type,source_release_key,version,identity_key,immutable_key,name,tag_name,prerelease,url,raw_payload,first_observed_at,created_at) VALUES(201,10,30,'gitea','a','1','a','a','First release','v1',0,'url','{}','2026-01-01T00:00:00','2026-01-01T00:00:00');
	INSERT INTO tracker_release_history(id,aggregate_tracker_id,identity_key,immutable_key,version,primary_source_release_history_id,created_at) VALUES(401,71,'a','a','1',201,'2026-01-01T00:00:00');`)
	const body = `{"name":"app","primary_changelog_source_key":"git","sources":[{"id":10,"source_key":"git","source_type":"forgejo","source_config":{"repo":"org/repo","instance":"https://codeberg.org/"}}]}`
	ctx := t.Context()
	const stamp = "2026-01-01T00:00:00"
	if err := q.transaction(ctx, func(tx *sql.Tx) error {
		item := selection.Candidate{Kind: "gitea", Release: discovery.Release{Tag: "v1", Version: "1"}, Tracker: "app"}
		if err := saveCandidates(ctx, tx, 10, "gitea", nil, []selection.Candidate{item}, stamp); err != nil {
			return err
		}
		return refreshSourceSelections(ctx, tx, 10, stamp)
	}); err != nil {
		t.Fatal(err)
	}
	if err := saveSourceConfig(t, q, "app", strings.Replace(body, "org/repo", "other/repo", 1)); err == nil {
		t.Fatal("reclassified a different repository")
	}
	if err := saveSourceConfig(t, q, "app", body); err != nil {
		t.Fatal(err)
	}
	rows, err := loadSelections(ctx, 71, q.db.QueryContext)
	if err != nil || len(rows) != 1 || rows[0].State != "ready" || rows[0].SourceType != "forgejo" {
		t.Fatalf("selection after switch: %+v %v", rows, err)
	}
	eqQuery(t, q, "1", `SELECT count(*) FROM source_release_history WHERE id=201 AND tracker_source_id=10 AND source_type='forgejo' AND first_source_fetch_run_id=30`)
	page, err := q.ListGlobalReleasesPage(t.Context(), trackermgmt.HistoryFilter{SourceType: "forgejo", Limit: 5})
	if err != nil || page["total"] != 1 {
		t.Fatal("history lost after switching", err, page)
	}
}
