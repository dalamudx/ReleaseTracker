package runtimeprobe

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestReleasedEngineImages(t *testing.T) {
	path := os.Getenv("RT_ENGINE_IMAGES")
	if path == "" {
		t.Skip("requires released SDK image conversations")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Kind, Name            string
		Container, Image, Ref map[string]any
		Status                int
		Value                 string
		Failed                bool
		Calls                 []string
		Containers            []map[string]any
		Missing               []string
		Images                map[string]string
		Targets               []map[string]any
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) != 34 {
		t.Fatal("incomplete oracle", len(cases))
	}
	for _, c := range cases {
		t.Run(c.Kind+"/"+c.Name, func(t *testing.T) {
			prefix := ""
			if c.Kind == "podman" {
				prefix = "/v4.0.0/libpod"
			}
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "GET" {
					t.Error("unexpected mutation")
					http.Error(w, "unexpected method", http.StatusMethodNotAllowed)
					return
				}
				switch {
				case r.URL.Path == prefix+"/containers/json":
					if r.URL.Query().Get("all") != "true" {
						t.Error("stopped containers omitted")
					}
					json.NewEncoder(w).Encode(c.Containers)
				case c.Ref["mode"] == "docker_compose" && strings.HasPrefix(r.URL.Path, prefix+"/containers/") && strings.HasSuffix(r.URL.Path, "/json"):
					id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, prefix+"/containers/"), "/json")
					if !slices.Contains(c.Missing, id) {
						for _, container := range c.Containers {
							if id == text(container["Id"]) || id == strings.TrimPrefix(text(container["Name"]), "/") {
								json.NewEncoder(w).Encode(container)
								return
							}
						}
					}
					http.NotFound(w, r)
				case r.URL.Path == prefix+"/containers/"+text(c.Ref["container_id"])+"/json":
					w.WriteHeader(c.Status)
					json.NewEncoder(w).Encode(c.Container)
				case strings.HasPrefix(r.URL.Path, prefix+"/images/") && strings.HasSuffix(r.URL.Path, "/json"):
					json.NewEncoder(w).Encode(c.Image)
				default:
					t.Error("unexpected native route", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			client := &Engine{client: server.Client(), target: server.URL + prefix + "/version"}
			defer client.Close()
			if c.Ref["mode"] == "docker_compose" {
				targets, discoveryErr := client.ContainerTargets(t.Context(), c.Kind)
				wire, e := json.Marshal(targets)
				var got []map[string]any
				if e != nil || json.Unmarshal(wire, &got) != nil || (discoveryErr != nil) != (c.Targets == nil) || !reflect.DeepEqual(got, c.Targets) {
					t.Fatalf("target discovery: %v %v; released %v", got, discoveryErr, c.Targets)
				}
				images, err := client.ComposeImages(t.Context(), c.Ref)
				if (err != nil) != c.Failed || (!c.Failed && !reflect.DeepEqual(images, c.Images)) {
					t.Fatalf("got %v %v; released %v failed=%t", images, err, c.Images, c.Failed)
				}
				return
			}
			value, err := client.ContainerImage(t.Context(), c.Ref)
			if value != c.Value || (err != nil) != c.Failed {
				t.Fatalf("got %q %v; released %q failed=%t", value, err, c.Value, c.Failed)
			}
			// The released SDK reads the same image twice when it has no tags; reuse one response.
			if int(calls.Load()) != min(len(c.Calls), 2) {
				t.Fatal("unexpected read count", calls.Load(), c.Calls)
			}
		})
	}
}
