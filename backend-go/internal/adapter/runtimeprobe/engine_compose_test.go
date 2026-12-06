package runtimeprobe

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEngineComposeImages(t *testing.T) {
	for _, kind := range []string{"docker", "podman"} {
		for _, drift := range []bool{false, true} {
			t.Run(kind+map[bool]string{false: "/replicas", true: "/drift"}[drift], func(t *testing.T) {
				prefix := ""
				if kind == "podman" {
					prefix = "/v4.0.0/libpod"
				}
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != "GET" {
						t.Error("unexpected mutation")
						http.Error(w, "method", 405)
						return
					}
					if r.URL.Path == prefix+"/containers/json" {
						if r.URL.Query().Get("all") != "true" {
							t.Error("stopped containers omitted")
						}
						json.NewEncoder(w).Encode([]map[string]string{{"Id": "one"}, {"Id": "two"}, {"Id": "foreign"}})
						return
					}
					id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, prefix+"/containers/"), "/json")
					if id != "one" && id != "two" && id != "foreign" {
						t.Error("unexpected inspect", r.URL.Path)
						http.NotFound(w, r)
						return
					}
					project, image := "fixture", "nginx:1"
					if id == "foreign" {
						project = "other"
					}
					if drift && id == "two" {
						image = "nginx:2"
					}
					json.NewEncoder(w).Encode(map[string]any{"Id": id, "Config": map[string]any{"Image": image, "Labels": map[string]string{"com.docker.compose.project": project, "com.docker.compose.service": " web "}}})
				}))
				defer server.Close()
				client := &Engine{client: server.Client(), target: server.URL + prefix + "/version"}
				defer client.Close()
				images, err := client.ComposeImages(t.Context(), map[string]any{"mode": "docker_compose", "project": "fixture", "services": []string{"not-a-filter"}})
				if drift {
					if err != ErrResponse || images != nil {
						t.Fatal(images, err)
					}
					return
				}
				if err != nil || len(images) != 1 || images["web"] != "nginx:1" {
					t.Fatal(images, err)
				}
				if _, err = client.ComposeImages(t.Context(), map[string]any{"mode": "container", "project": "fixture"}); err != ErrResponse {
					t.Fatal(err)
				}
			})
		}
	}
}
