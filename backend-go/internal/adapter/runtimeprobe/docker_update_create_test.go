package runtimeprobe

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDockerUpdateImageDefaults(t *testing.T) {
	for _, tt := range []struct {
		field string
		value any
	}{
		{"Entrypoint", []any{"/init"}}, {"Cmd", []any{"start"}}, {"User", "1001"}, {"WorkingDir", "/app"}, {"StopSignal", "SIGQUIT"},
		{"Env", []any{"NEW=1"}}, {"Labels", map[string]any{"new": "1"}}, {"ExposedPorts", map[string]any{"1234/tcp": map[string]any{}}}, {"Healthcheck", map[string]any{"Test": []any{"CMD", "true"}, "Interval": json.Number("9000000000")}}, {"Volumes", map[string]any{"/data": map[string]any{}}},
	} {
		t.Run(tt.field, func(t *testing.T) {
			defaults := map[string]any{tt.field: tt.value}
			body := map[string]any{}
			if tt.field == "Healthcheck" {
				body[tt.field] = map[string]any{"Test": []any{"NONE"}}
			}
			if checkDockerImageDefaults(body, defaults) == nil {
				t.Fatal("accepted an unreviewed default")
			}
			body[tt.field] = tt.value
			if tt.field == "Env" {
				body[tt.field] = []any{"NEW=kept"}
			}
			if tt.field == "Volumes" {
				delete(body, tt.field)
				body["HostConfig"] = map[string]any{"Binds": []any{"data:/data:ro"}}
			}
			if err := checkDockerImageDefaults(body, defaults); err != nil {
				t.Fatal("rejected explicit configuration", err)
			}
		})
	}
}

func TestDockerLiveUpdatePreflight(t *testing.T) {
	dir := os.Getenv("RT_DOCKER_UPDATE_DIR")
	if dir == "" {
		t.Skip("requires dedicated DinD")
	}
	e, err := NewEngine(dedicatedDockerMaterial(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx := t.Context()
	ref := map[string]any{"mode": "container", "container_name": "update-source"}
	id, err := e.DockerDaemonID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	current, err := e.inspectContainer(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	base, err := engineReviewSnapshot("docker", current, text(obj(current["Config"])["Image"]), map[string]any{"kind": "docker", "daemon_id": id, "schema": json.Number("1")})
	if err != nil {
		t.Fatal(err)
	}
	for _, pin := range []string{"fixture:new", os.Getenv("RT_REJECTED_PIN")} {
		if b, err := e.dockerUpdateCreate(ctx, base, pin); !errors.Is(err, ErrResponse) || b != nil {
			t.Fatal("accepted unreviewed target", err)
		}
	}
	body, err := e.dockerUpdateCreate(ctx, base, os.Getenv("RT_APPROVED_PIN"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "update.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
}
