package sqlite

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/domain/trackermgmt"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/gin-gonic/gin"
)

func TestGlobalReleasesPage(t *testing.T) {
	q, _ := newTestQueue(t)
	execQueue(t, q, `
		INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'app','now','now'),(72,'other','now','now');
		INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,source_config,created_at,updated_at) VALUES
		(10,71,'repo','github','{"release_channels":[{"release_channel_key":"repo-stable","name":"stable","type":"release","include_pattern":"^v","exclude_pattern":"skip"},{"release_channel_key":"repo-pre","name":"preview","type":"prerelease"}]}','now','now'),
		(11,72,'image','container','{}','now','now');
		INSERT INTO source_fetch_runs(id,tracker_source_id,trigger_mode,status,started_at,created_at) VALUES
		(30,10,'manual','success','now','now'),(31,11,'manual','success','now','now');
		INSERT INTO source_release_history(id,tracker_source_id,first_source_fetch_run_id,source_type,source_release_key,version,identity_key,immutable_key,name,tag_name,prerelease,url,raw_payload,first_observed_at,created_at) VALUES
		(201,10,30,'github','a','1','a','a','First release','v1',0,'url','{}','now','now'),
		(202,10,30,'github','b','2','b','b','Second release','v2',0,'url','{"channel_name":"stable"}','now','now'),
		(203,10,30,'github','c','3','c','c','Third release','v3-skip',0,'url','{}','now','now'),
		(204,10,30,'github','d','4','d','d','Fourth release','v4-rc',1,'url','{}','now','now'),
		(205,11,31,'container','e','5','e','e','Image','5',0,'url','{}','now','now');
		UPDATE source_release_history SET body='notes',changelog_url='changes',commit_sha='abcdef' WHERE id=201;
		INSERT INTO tracker_release_history(id,aggregate_tracker_id,identity_key,immutable_key,version,digest,primary_source_release_history_id,created_at) VALUES
		(401,71,'identity-a','a','old','sha256:abc',201,'now'),(402,71,'b','b','2','',202,'now'),
		(403,71,'c','c','3','',203,'now'),(404,71,'d','d','4','',204,'now'),(405,72,'e','e','5','',205,'now');
	`)
	page := func(f trackermgmt.HistoryFilter, total int, ids ...int64) []fields {
		t.Helper()
		res, err := q.ListGlobalReleasesPage(t.Context(), f)
		if err != nil || res["total"] != total || res["skip"] != f.Skip || res["limit"] != f.Limit {
			t.Fatalf("filter %+v: %v, %v", f, res, err)
		}
		items := res["items"].([]fields)
		if items == nil || len(items) != len(ids) {
			t.Fatalf("want %v, got %v", ids, items)
		}
		for i, id := range ids {
			if items[i]["tracker_release_history_id"] != id {
				t.Fatalf("want %v, got %v", ids, items)
			}
		}
		return items
	}
	token := fixtureApprover(t, q)
	r := gin.New()
	controller.RegisterSPAListReads(r, q, identity.Access{Reader: sessionQueries{q.db}, KeyFunc: q.JWTKey})
	get := func(query string, status int) fields {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/releases?"+query, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		var body fields
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != status {
			t.Fatalf("%s: HTTP %d %s", query, rec.Code, rec.Body)
		}
		return body
	}
	get("channel=repo-stable", 400)
	get("tracker=app&channel=stable", 400)
	get("prerelease=maybe", 422)
	get("skip=bad", 422)
	get("include_history=true", 400)
	got := get("source_type=github&prerelease=false&skip=1&limit=1", 200)
	if got["total"] != float64(3) || got["items"].([]any)[0].(fields)["tracker_release_history_id"] != float64(402) {
		t.Fatalf("wrong filtered HTTP page: %v", got)
	}
	got = get("tracker=app&channel=repo-stable&limit=1&skip=1", 200)
	if got["total"] != float64(2) || got["items"].([]any)[0].(fields)["channel_type"] != "release" {
		t.Fatalf("wrong channel HTTP page: %v", got)
	}
	page(trackermgmt.HistoryFilter{Limit: 1}, 5, 405)
	page(trackermgmt.HistoryFilter{Limit: 1, SourceType: "github", Prerelease: point(false)}, 3, 403)
	page(trackermgmt.HistoryFilter{Limit: 1, Prerelease: point(true)}, 1, 404)
	filter := trackermgmt.HistoryFilter{Limit: 1, Tracker: "app", SourceType: "github", Search: " RELEASE ", Channel: point("repo-stable"), Prerelease: point(false)}
	page(filter, 2, 402)
	filter.Skip = 1
	item := page(filter, 2, 401)[0]
	source := item["primary_source"].(fields)
	if source["source_key"] != "repo" || source["source_type"] != "github" || source["source_release_history_id"] != int64(201) ||
		item["prerelease"] != false || item["channel_name"] != "stable" || item["version"] != "1" || item["published_at"] != nil ||
		item["identity_key"] != "identity-a" || item["body"] != "notes" || item["changelog_url"] != "changes" || item["commit_sha"] != "abcdef" {
		t.Fatalf("incomplete history: %v", item)
	}
	filter.Skip = 2
	page(filter, 2)
	for _, needle := range []string{"FIRST RELEASE", "identity-a", "sha256:abc", "abcdef"} {
		page(trackermgmt.HistoryFilter{Limit: 10, Search: needle}, 1, 401)
	}
	for _, tracker := range []string{"app", "other"} {
		key := "stable"
		if tracker == "other" {
			key = "repo-stable"
		}
		if _, err := q.ListGlobalReleasesPage(t.Context(), trackermgmt.HistoryFilter{Tracker: tracker, Channel: &key}); !errors.Is(err, trackermgmt.ErrChannelNotFound) {
			t.Fatalf("accepted invalid channel %q for %q: %v", key, tracker, err)
		}
	}
	now := time.Date(2026, 6, 2, 12, 0, 0, 0, time.Local)
	q.now = func() time.Time { return now }
	execQueue(t, q, `UPDATE tracker_release_history SET created_at=CASE id WHEN 401 THEN ? WHEN 402 THEN ? WHEN 403 THEN ? WHEN 404 THEN ? ELSE 'unknown' END`, fetchStamp(now), fetchStamp(now.Add(-24*time.Hour)), now.Add(-23*time.Hour).UTC().Format(time.RFC3339), fetchStamp(now.Add(time.Hour)))
	execQueue(t, q, `UPDATE source_release_history SET published_at='2026-06-01T16:30:00' WHERE id=201; INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.timezone','Asia/Shanghai','now')`)
	stats, err := q.GetReleaseStats(t.Context(), now)
	if err != nil || stats.RecentReleases != 2 || stats.UnknownPublished != 4 || len(stats.DailyStats) != 30 || stats.DailyStats[29].Channels["stable"] != 1 {
		t.Fatalf("unexpected stats: %+v, %v", stats, err)
	}
	page(trackermgmt.HistoryFilter{Limit: 10, Recent: true}, 2, 401, 403)
	channel := "repo-stable"
	page(trackermgmt.HistoryFilter{Limit: 1, Recent: true, Tracker: "app", Channel: &channel}, 1, 401)
}
