package runtimeprobe

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPodmanRecoveryPreflight(t *testing.T) {
	cid := strings.Repeat("a", 64)
	image := "sha256:" + strings.Repeat("b", 64)
	for _, c := range []string{"managed", "approved-unmanaged", "stale-member", "foreign-owner", "incomplete-markers", "lost-markers", "new-markers", "pod-member", "missing-image", "wrong-image", "tag-only"} {
		t.Run(c, func(t *testing.T) {
			labels := map[string]any{"releasetracker.io/managed-by": "installation", "releasetracker.io/schema": "1", "releasetracker.io/target-id": "executor:4"}
			member := map[string]any{"container_id": cid, "name": "fixture", "marker_state": "managed", "markers": labels}
			config := map[string]any{"Labels": labels}
			live := map[string]any{"Id": cid, "Name": "fixture", "Config": config}
			ev := map[string]any{"schema": json.Number("1"), "config_observed": true, "image_id": image}
			snap := map[string]any{"container_id": strings.Repeat("c", 64), "container_name": "fixture", "deployment_environment_type": "podman", "create_config": map[string]any{}, "recovery_evidence": ev}
			switch c {
			case "approved-unmanaged":
				member["marker_state"] = "approved_unmanaged"
				delete(config, "Labels")
			case "stale-member":
				member["container_id"] = snap["container_id"]
			case "foreign-owner":
				config["Labels"] = map[string]any{"releasetracker.io/managed-by": "other", "releasetracker.io/schema": "1", "releasetracker.io/target-id": "executor:4"}
			case "incomplete-markers":
				config["Labels"] = map[string]any{"releasetracker.io/schema": "1"}
			case "lost-markers":
				delete(config, "Labels")
			case "new-markers":
				member["marker_state"] = "approved_unmanaged"
			case "pod-member":
				live["Pod"] = "another"
			case "tag-only":
				ev["image_id"] = "fixture:old"
			}
			images := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Errorf("unexpected method %s", r.Method)
				}
				switch r.URL.Path {
				case "/libpod/containers/fixture/json":
					json.NewEncoder(w).Encode(live)
				case "/libpod/images/" + image + "/json":
					images++
					switch c {
					case "missing-image":
						http.NotFound(w, r)
					case "wrong-image":
						json.NewEncoder(w).Encode(map[string]string{"Id": cid})
					default:
						json.NewEncoder(w).Encode(map[string]string{"Id": strings.TrimPrefix(image, "sha256:")})
					}
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			e := Engine{target: srv.URL + "/libpod/version", client: srv.Client()}
			_, id, err := e.podmanRecoveryPreflight(t.Context(), map[string]any{"mode": "container", "container_name": "fixture"}, snap, member)
			ok := c == "managed" || c == "approved-unmanaged"
			if (err == nil) != ok || ok && id != image || !ok && id != "" {
				t.Fatal("incorrect preflight", id, err)
			}
			want := 0
			if ok || c == "wrong-image" || c == "missing-image" {
				want = 1
			}
			if images != want {
				t.Fatal("unexpected image lookups", images)
			}
		})
	}
}
