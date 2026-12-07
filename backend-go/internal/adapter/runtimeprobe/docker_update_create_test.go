package runtimeprobe

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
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

func TestDockerPullResultRequiresCleanStream(t *testing.T) {
	for _, tt := range []struct {
		stream string
		ok     bool
	}{
		{"", false}, {`{"status":"Pulling"}` + "\n" + `{"error":"not found"}`, false}, {`{"errorDetail":{"message":"failed"}}`, false}, {`{"status":"Pulling"}` + "\n{", false}, {`{"status":"Pulling"}` + "\n" + `{"status":"Done"}`, true},
	} {
		if ok := dockerPullResult(strings.NewReader(tt.stream)) == nil; ok != tt.ok {
			t.Errorf("stream accepted=%v, want %v", ok, tt.ok)
		}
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
	if mode := os.Getenv("RT_DOCKER_REPLACE_MODE"); mode != "" {
		pin := os.Getenv("RT_APPROVED_PIN")
		target := imageRepository(pin) + ":approved"
		permit := func(context.Context) error { return nil }
		if mode == "late-retag" {
			permit = func(ctx context.Context) error {
				_, err := e.recoveryWrite(ctx, func(context.Context) error { return nil }, "POST", "/images/"+text(current["Image"])+"/tag?"+url.Values{"repo": {imageRepository(pin)}, "tag": {"approved"}}.Encode(), nil, 201)
				return err
			}
		}
		owner := map[string]string{"releasetracker.io/managed-by": "fixture", "releasetracker.io/deployment-id": "run", "releasetracker.io/target-id": "target", "releasetracker.io/schema": "1"}
		denied := errors.New("receipt not persisted")
		called := false
		err := e.replaceDockerUpdate(ctx, ref, base, target, pin, owner, permit, func(_ context.Context, cid string) error {
			called = true
			if mode == "receipt" {
				return denied
			}
			return os.WriteFile(filepath.Join(dir, "updated-id"), []byte(cid), 0600)
		})
		switch mode {
		case "retag":
			if !errors.Is(err, ErrWorkloadChanged) || called {
				t.Fatal("accepted moved tag", err)
			}
		case "late-retag":
			if !errors.Is(err, ErrWorkloadChanged) || !called {
				t.Fatal("started candidate from moved tag", err)
			}
		case "receipt":
			if !errors.Is(err, denied) || !called {
				t.Fatal("receipt gate", err)
			}
		case "success":
			if err != nil || !called {
				t.Fatal("replace", err)
			}
		default:
			t.Fatal("unexpected test mode")
		}
		return
	}
	for _, pin := range []string{"fixture:new", os.Getenv("RT_REJECTED_PIN")} {
		if b, err := e.dockerUpdateCreate(ctx, base, pin); !errors.Is(err, ErrResponse) || b != nil {
			t.Fatal("accepted unreviewed target", err)
		}
	}
	pin := os.Getenv("RT_APPROVED_PIN")
	denied := errors.New("denied")
	if err := e.pullDockerUpdateImage(ctx, base, pin, func(context.Context) error { return denied }); !errors.Is(err, denied) {
		t.Fatal("pull without permit", err)
	}
	missing := imageRepository(pin) + "@sha256:" + strings.Repeat("0", 64)
	if err := e.pullDockerUpdateImage(ctx, base, missing, func(context.Context) error { return nil }); err == nil {
		t.Fatal("registry did not have requested manifest")
	}
	if err := e.pullDockerUpdateImage(ctx, base, pin, func(context.Context) error { return nil }); err != nil {
		t.Fatal("pull approved manifest", err)
	}
	body, err := e.dockerUpdateCreate(ctx, base, pin)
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
