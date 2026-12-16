package runtimeprobe

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDockerRecoveryInspectBindsBothDaemonReads(t *testing.T) {
	cid := strings.Repeat("a", 64)
	for _, c := range []struct {
		name, before, after, observedName string
		info, inspect                     int
		ok                                bool
	}{
		{"stable", "daemon-01", "daemon-01", "fixture", 2, 1, true},
		{"other-engine", "daemon-02", "daemon-02", "fixture", 1, 0, false},
		{"replaced-during-read", "daemon-01", "daemon-02", "fixture", 2, 1, false},
		{"other-container", "daemon-01", "daemon-01", "other", 2, 1, false},
		{"replacement-id", "daemon-01", "daemon-01", "fixture", 2, 1, true},
		{"replacement-id-other-name", "daemon-01", "daemon-01", "other", 2, 1, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			info, inspect := 0, 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Errorf("unexpected method %s", r.Method)
				}
				switch r.URL.Path {
				case "/info":
					info++
					id := c.before
					if info > 1 {
						id = c.after
					}
					json.NewEncoder(w).Encode(map[string]string{"ID": id})
				case "/containers/fixture/json", "/containers/" + cid + "/json":
					inspect++
					fmt.Fprintf(w, `{"Id":%q,"Name":%q,"HostConfig":{"Memory":9007199254740993}}`, cid, "/"+c.observedName)
				default:
					t.Errorf("unexpected path %q", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			e := Engine{target: srv.URL + "/version", client: srv.Client()}
			ref := map[string]any{"mode": "container", "container_name": "fixture"}
			snap := map[string]any{"deployment_environment_type": "docker", "engine_identity": map[string]any{"schema": json.Number("1"), "kind": "docker", "daemon_id": "daemon-01"}}
			if strings.HasPrefix(c.name, "replacement-id") {
				delete(ref, "container_name")
				ref["container_id"] = cid
				snap["container_id"] = strings.Repeat("b", 64)
				snap["container_name"] = "/fixture"
			}
			result, err := e.inspectDockerRecovery(t.Context(), ref, snap)
			if (err == nil) != c.ok || info != c.info || inspect != c.inspect || !c.ok && result != nil {
				t.Fatal("unexpected read result", err, info, inspect)
			}
			if c.ok && obj(result["HostConfig"])["Memory"] != json.Number("9007199254740993") {
				t.Fatal("inspect rounded an integer")
			}
		})
	}
}
