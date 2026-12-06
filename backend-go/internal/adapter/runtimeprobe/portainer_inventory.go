package runtimeprobe

import (
	"context"
	"encoding/json"
	"fmt"
	"gopkg.in/yaml.v3"
	"io"
	"net/url"
	"regexp"
	"strings"
)

var nativeContainerID = regexp.MustCompile(`^[a-f0-9]{64}$`)

type StackServiceEvidence struct {
	Image       string `json:"image"`
	Replicas    int    `json:"replicas"`
	ImageID     string `json:"image_id"`
	Healthcheck bool   `json:"healthcheck"`
}
type StackEvidence struct {
	Schema   int                             `json:"schema"`
	Engine   string                          `json:"engine_id"`
	Services map[string]StackServiceEvidence `json:"services"`
}

func stackServiceSpec(raw string) (map[string]StackServiceEvidence, error) {
	var d map[string]any
	decoder := yaml.NewDecoder(strings.NewReader(raw))
	if decoder.Decode(&d) != nil || decoder.Decode(new(any)) != io.EOF || d["include"] != nil {
		return nil, ErrStack
	}
	services := obj(d["services"])
	if len(services) == 0 {
		return nil, ErrStack
	}
	out := map[string]StackServiceEvidence{}
	for name, value := range services {
		v := obj(value)
		image := text(v["image"])
		if name == "" || strings.TrimSpace(image) == "" || strings.Contains(image, "$") || v["build"] != nil || v["extends"] != nil || v["profiles"] != nil {
			return nil, ErrStack
		}
		if p := v["pull_policy"]; p != nil && p != "missing" && p != "if_not_present" && p != "never" {
			return nil, ErrStack
		}
		deploy := obj(v["deploy"])
		if v["deploy"] != nil && deploy == nil {
			return nil, ErrStack
		}
		num := 1
		n, hasReplicas := deploy["replicas"]
		if !hasReplicas {
			n = v["scale"]
		}
		if n != nil || hasReplicas {
			var ok bool
			num, ok = n.(int)
			if !ok || num < 1 {
				return nil, ErrStack
			}
		}
		if scale, exists := v["scale"]; exists && scale != num {
			return nil, ErrStack
		}
		out[name] = StackServiceEvidence{Image: image, Replicas: num}
	}
	return out, nil
}

// CaptureNative checks every listed container independently and verifies the same engine on both sides. An inspect 404 during capture is missing evidence, not a successful empty inventory.
func (s StackReview) CaptureNative(ctx context.Context) (StackEvidence, error) {
	return s.captureNative(ctx, nil, nil)
}
func (s StackReview) captureNative(ctx context.Context, stable map[string]string, inspections map[string][]byte) (StackEvidence, error) {
	spec, e := stackServiceSpec(s.original)
	if e != nil {
		return StackEvidence{}, e
	}
	return s.captureNativeSpec(ctx, stable, inspections, spec)
}

func (s StackReview) captureNativeSpec(ctx context.Context, stable map[string]string, inspections map[string][]byte, spec map[string]StackServiceEvidence) (StackEvidence, error) {
	p := s.client
	if p == nil || s.ref.Endpoint != p.endpointID {
		return StackEvidence{}, ErrStack
	}
	engine, e := p.StackEngineIdentity(ctx, s.ref.Endpoint)
	if e != nil {
		return StackEvidence{}, e
	}
	prefix := fmt.Sprintf("%s/%d/docker", p.target, s.ref.Endpoint)
	filter, _ := json.Marshal(map[string][]string{"label": {"com.docker.compose.project=" + s.ref.Name}})
	b, e := p.get(ctx, prefix+"/containers/json?"+url.Values{"all": {"true"}, "filters": {string(filter)}}.Encode())
	if e != nil {
		return StackEvidence{}, e
	}
	var listing []struct{ Id string }
	if json.Unmarshal(b, &listing) != nil || listing == nil || len(listing) > 1024 {
		return StackEvidence{}, ErrStack
	}
	seen := map[string]bool{}
	var totalBytes int
	counts := map[string]int{}
	for _, candidate := range listing {
		id := candidate.Id
		if !nativeContainerID.MatchString(id) || seen[id] {
			return StackEvidence{}, ErrStack
		}
		seen[id] = true
		b, e = p.get(ctx, prefix+"/containers/"+id+"/json")
		if stable != nil && e == ErrMissing {
			return StackEvidence{}, errConverging
		}
		if e != nil {
			return StackEvidence{}, e
		}
		var row struct {
			Id, Image    string
			RestartCount *int
			State        struct {
				Status                            string
				Running, Paused, Restarting, Dead bool
				Health                            struct{ Status string }
			}
			Config struct {
				Image       string
				Labels      map[string]string
				Healthcheck struct{ Test []string }
			}
		}
		if json.Unmarshal(b, &row) != nil || row.Id != id || row.Config.Labels["com.docker.compose.project"] != s.ref.Name {
			return StackEvidence{}, ErrStack
		}
		if strings.EqualFold(row.Config.Labels["com.docker.compose.oneoff"], "true") {
			continue
		}
		service := row.Config.Labels["com.docker.compose.service"]
		expected, ok := spec[service]
		if !ok || row.Config.Image != expected.Image || !pinnedDigest.MatchString(row.Image) {
			if stable != nil {
				return StackEvidence{}, errConverging
			}
			return StackEvidence{}, ErrStack
		}
		test := row.Config.Healthcheck.Test
		health := len(test) > 0 && !(len(test) == 1 && test[0] == "NONE")
		if stable != nil {
			if row.State.Status != "running" || !row.State.Running || row.State.Paused || row.State.Restarting || row.State.Dead || row.RestartCount == nil || *row.RestartCount < 0 || health && row.State.Health.Status != "healthy" {
				return StackEvidence{}, errConverging
			}
			stable[id] = fmt.Sprintf("%s:%d", row.Image, *row.RestartCount)
		}
		if counts[service] > 0 && (row.Image != expected.ImageID || health != expected.Healthcheck) {
			if stable != nil {
				return StackEvidence{}, errConverging
			}
			return StackEvidence{}, ErrStack
		}
		expected.ImageID, expected.Healthcheck = row.Image, health
		spec[service] = expected
		counts[service]++
		if inspections != nil {
			totalBytes += len(b)
			if totalBytes > 32<<20 {
				return StackEvidence{}, ErrStack
			}
			inspections[id] = b
		}
	}
	for service, want := range spec {
		if counts[service] != want.Replicas {
			if stable != nil {
				return StackEvidence{}, errConverging
			}
			return StackEvidence{}, ErrStack
		}
	}
	again, e := p.StackEngineIdentity(ctx, s.ref.Endpoint)
	if e != nil || again != engine {
		return StackEvidence{}, ErrStack
	}
	return StackEvidence{1, engine, spec}, nil
}
