package runtimeprobe

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestDedicatedContainerAutoPorts(t *testing.T) {
	e := dedicatedEngine(t)
	id, want := os.Getenv("RT_ENGINE_CONTAINER"), os.Getenv("RT_AUTO_SELECTED")
	if !nativeContainerID.MatchString(id) || want != "runtime_native_healthcheck" && want != "runtime_native_fallback" {
		t.Fatal("invalid isolated fixture")
	}
	mode, ports, err := e.ContainerAutoPorts(t.Context(), id)
	if err != nil || mode != want || len(ports) != 0 {
		t.Fatalf("got %s %v %v; expected %s without a TCP target", mode, ports, err, want)
	}
}
func TestReleasedEngineAutoProbe(t *testing.T) {
	path := os.Getenv("RT_AUTO_CASES")
	if path == "" {
		t.Skip("requires released engine auto-probe cases")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Selected, Category string
		Members                  map[string][]map[string]any
		Services                 []string
		Ports                    []int
	}
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.UseNumber()
	if err := d.Decode(&cases); err != nil || len(cases) != 14 {
		t.Fatalf("invalid oracle: %d cases, %v", len(cases), err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			mode, ports, err := engineAutoPorts(c.Members, c.Services)
			if mode != c.Selected || !slices.Equal(ports, c.Ports) || err != nil && err.Error() != c.Category || err == nil && c.Category != "ok" {
				t.Fatalf("got %s %v %v; want %s %v %s", mode, ports, err, c.Selected, c.Ports, c.Category)
			}
		})
	}
}

func TestDisabledNativeCheckUsesPublishedPort(t *testing.T) {
	m := map[string][]map[string]any{"container": {{"State": map[string]any{"Running": true}, "Config": map[string]any{"Healthcheck": map[string]any{"Test": []any{"NONE"}}}, "NetworkSettings": map[string]any{"Ports": map[string]any{"80/tcp": []any{map[string]any{"HostPort": "8080"}}}}}}}
	mode, ports, err := engineAutoPorts(m, nil)
	if err != nil || mode != "host_port_tcp" || !slices.Equal(ports, []int{8080}) {
		t.Fatal(mode, ports, err)
	}
}
func TestEngineAutoProbeRejectsIncompleteInspect(t *testing.T) {
	m := map[string][]map[string]any{"api": {{"State": map[string]any{}, "NetworkSettings": map[string]any{}}}}
	if _, _, err := engineAutoPorts(m, nil); !errors.Is(err, ErrResponse) {
		t.Fatalf("missing port inventory accepted: %v", err)
	}
	m["api"][0]["NetworkSettings"] = map[string]any{"Ports": nil}
	if _, _, err := engineAutoPorts(m, []string{"api", "worker"}); !errors.Is(err, ErrResponse) {
		t.Fatalf("missing selected service accepted: %v", err)
	}
	m["api"][0]["NetworkSettings"] = map[string]any{"Ports": map[string]any{"53/udp": []any{map[string]any{"HostPort": "5353"}}}}
	if mode, ports, err := engineAutoPorts(m, nil); mode != "host_port_tcp" || ports != nil || !errors.Is(err, errAutoProbeTarget) {
		t.Fatalf("UDP mapping selected for TCP: %v %v %v", mode, ports, err)
	}
}
