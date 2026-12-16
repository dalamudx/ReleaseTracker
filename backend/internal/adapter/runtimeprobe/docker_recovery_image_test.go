package runtimeprobe

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDockerRecoveryImage(t *testing.T) {
	id := "sha256:" + strings.Repeat("a", 64)
	for _, c := range []string{"present", "missing", "other-image", "tag-only", "other-daemon", "daemon-changed", "bad-health", "no-config"} {
		t.Run(c, func(t *testing.T) {
			ev := map[string]any{"schema": json.Number("1"), "image_id": id, "config_observed": true}
			cfg := map[string]any{}
			snap := map[string]any{"deployment_environment_type": "docker", "engine_identity": map[string]any{"schema": json.Number("1"), "kind": "docker", "daemon_id": "daemon-01"}, "recovery_evidence": ev, "create_config": cfg, "image": "fixture:old"}
			switch c {
			case "tag-only":
				ev["image_id"] = "fixture:old"
			case "bad-health":
				cfg["healthcheck"] = map[string]any{"Test": []any{"CMD", false}}
				ev["healthcheck"] = cfg["healthcheck"]
			case "no-config":
				ev["config_observed"] = false
			}
			infos, images := 0, 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("unexpected mutation")
				}
				switch r.URL.Path {
				case "/info":
					infos++
					if c == "other-daemon" || c == "daemon-changed" && infos == 2 {
						fmt.Fprint(w, `{"ID":"daemon-02"}`)
					} else {
						fmt.Fprint(w, `{"ID":"daemon-01"}`)
					}
				case "/images/" + id + "/json":
					images++
					if c == "missing" {
						http.NotFound(w, r)
					} else if c == "other-image" {
						fmt.Fprint(w, `{"Id":"fixture:old"}`)
					} else {
						fmt.Fprintf(w, `{"Id":%q}`, id)
					}
				default:
					t.Error("unexpected request", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			e := Engine{client: srv.Client(), target: srv.URL + "/version"}
			got, err := e.recoveryImage(t.Context(), snap)
			if (err == nil) != (c == "present") || err == nil && got != id || err != nil && got != "" {
				t.Fatal("incorrect image acceptance", got, err)
			}
			if (c == "tag-only" || c == "bad-health" || c == "no-config") && infos+images != 0 || c == "other-daemon" && images != 0 {
				t.Fatal("read beyond failed precondition")
			}
		})
	}
}

func TestDockerLiveRecoveryImage(t *testing.T) {
	dir := os.Getenv("RT_DOCKER_IMAGE_DB")
	if dir == "" {
		t.Skip("requires dedicated DinD")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "saved.json"))
	if err != nil {
		t.Fatal(err)
	}
	var snap map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err = dec.Decode(&snap); err != nil {
		t.Fatal(err)
	}
	socket, err := os.ReadFile(filepath.Join(dir, "socket"))
	if err != nil {
		t.Fatal(err)
	}
	e, err := NewEngine(deployenv.Material{Kind: "docker", Config: map[string]any{"socket": string(socket)}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	got, err := e.recoveryImage(t.Context(), snap)
	if os.Getenv("RT_IMAGE_REMOVED") == "1" {
		if got != "" || !errors.Is(err, ErrMissing) {
			t.Fatal("missing image resolved", err)
		}
	} else if err != nil || got != obj(snap["recovery_evidence"])["image_id"] {
		t.Fatal("captured image unavailable", err)
	}
}
