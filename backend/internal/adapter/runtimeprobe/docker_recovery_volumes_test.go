package runtimeprobe

import (
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestRecoveryVolumeNames(t *testing.T) {
	for _, c := range []struct {
		cfg  map[string]any
		want []string
		bad  bool
	}{
		{map[string]any{"volumes": map[string]any{"/host": nil, "fixture": nil}, "mounts": []any{map[string]any{"Type": "volume", "Source": "fixture"}, map[string]any{"Type": "tmpfs"}}}, []string{"fixture"}, false},
		{map[string]any{"volumes": []any{"one:/data:ro", "one:/other:rw", "/var/lib:/host"}}, []string{"one"}, false},
		{map[string]any{"mounts": []any{map[string]any{"Type": "volume"}}}, nil, true},
		{map[string]any{"volumes": []any{"/data"}}, nil, true},
		{map[string]any{"volumes": map[string]any{"../fixture": nil}}, nil, true},
	} {
		got, err := recoveryVolumeNames(c.cfg)
		if (err != nil) != c.bad || !slices.Equal(got, c.want) {
			t.Fatal(got, err)
		}
	}
}

func TestDockerLiveRecoveryVolumes(t *testing.T) {
	dir := os.Getenv("RT_DOCKER_VOLUME_DB")
	if dir == "" {
		t.Skip("requires dedicated DinD")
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
	id, err := e.DockerDaemonID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	snap := map[string]any{"deployment_environment_type": "docker", "engine_identity": map[string]any{"kind": "docker", "schema": json.Number("1"), "daemon_id": id}, "create_config": map[string]any{"volumes": map[string]any{"fixture-data": map[string]any{"bind": "/data", "mode": "rw"}}}}
	err = e.recoveryVolumes(t.Context(), snap)
	if os.Getenv("RT_VOLUME_REMOVED") == "1" {
		if !errors.Is(err, ErrMissing) {
			t.Fatal("missing volume accepted", err)
		}
	} else if err != nil {
		t.Fatal(err)
	}
}
