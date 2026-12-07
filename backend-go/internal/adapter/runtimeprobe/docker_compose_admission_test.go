package runtimeprobe

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

func TestDockerComposeReviewRejectsChangingMembers(t *testing.T) {
	for _, change := range []string{"none", "removed", "config"} {
		t.Run(change, func(t *testing.T) {
			ids := []string{strings.Repeat("a", 64), strings.Repeat("b", 64)}
			reads := 0
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("unexpected mutation")
					http.Error(w, "method", 405)
					return
				}
				enc := json.NewEncoder(w)
				switch r.URL.Path {
				case "/info":
					enc.Encode(map[string]string{"ID": "daemon-01"})
				case "/containers/json":
					reads++
					members := []map[string]string{{"Id": ids[0]}, {"Id": ids[1]}}
					if reads == 2 && change == "removed" {
						members = members[:1]
					}
					enc.Encode(members)
				case "/containers/" + ids[0] + "/json", "/containers/" + ids[1] + "/json":
					id := strings.Split(r.URL.Path, "/")[2]
					name := "api"
					if id == ids[1] {
						name = "worker"
					}
					enc.Encode(map[string]any{"Id": id, "Name": "/" + name, "Image": strings.Repeat("f", 64), "HostConfig": map[string]any{"ReadonlyRootfs": name == "worker" && reads == 2 && change == "config"}, "Config": map[string]any{"Image": "app:1", "Labels": map[string]string{"com.docker.compose.project": "p", "com.docker.compose.service": name}}})
				default:
					t.Error(r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer s.Close()
			e := Engine{target: s.URL + "/version", client: s.Client()}
			v, err := e.containerAdmission(t.Context(), runtimeconn.Material{Kind: "docker"}, deployplan.Object{"mode": "docker_compose", "project": "p"}, []byte("fixture"), deployplan.BoundServices{"api": {Tag: "2", Selection: "replace_tag_on_current_image", Reference: "tag"}})
			if reads != 2 || (err == nil) != (change == "none") || (v.evidence.Runtime != "") != (change == "none") {
				t.Fatal("unexpected group evidence", reads, err)
			}
		})
	}
}
