package runtimeprobe

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/legacyjson"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"gopkg.in/yaml.v3"
	"io"
	"maps"
	"slices"
	"strings"
)

type stackConfiguration struct {
	inspections                        map[string][]byte
	containers                         map[string][]recoveryObject
	evidence                           StackEvidence
	observed, desired, live, overrides recoveryObject
	images                             map[string]recoveryObject
}

func (stackConfiguration) String() string     { return "private Portainer configuration" }
func (s stackConfiguration) GoString() string { return s.String() }

func stackDocument(raw string) (recoveryObject, error) {
	var n yaml.Node
	d := yaml.NewDecoder(strings.NewReader(raw))
	if d.Decode(&n) != nil || d.Decode(new(any)) != io.EOF {
		return nil, ErrStack
	}
	stackDisplayYAML(&n)
	var m recoveryObject
	if n.Decode(&m) != nil || obj(m["services"]) == nil {
		return nil, ErrStack
	}
	return m, nil
}
func stackJSON(raw []byte) (recoveryObject, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var m recoveryObject
	if d.Decode(&m) != nil || m == nil || d.Decode(new(any)) != io.EOF {
		return nil, ErrStack
	}
	return m, nil
}

func (s StackReview) captureConfiguration(ctx context.Context) (stackConfiguration, error) {
	var zero stackConfiguration
	doc, e := stackDocument(s.original)
	if e != nil {
		return zero, e
	}
	patched, e := stackDocument(s.patched)
	if e != nil {
		return zero, e
	}
	env := s.env
	if env == nil {
		env = []any{}
	}
	capture := stackConfiguration{observed: recovery.NormalizeConfiguration(recoveryObject{"compose": doc, "env": env}), desired: recovery.NormalizeConfiguration(recoveryObject{"compose": patched, "env": env}), live: recoveryObject{}, overrides: recoveryObject{}, images: map[string]recoveryObject{}}
	capture.containers = map[string][]recoveryObject{}
	raw := map[string][]byte{}
	capture.inspections = raw
	capture.evidence, e = s.captureNative(ctx, nil, raw)
	if e != nil {
		return zero, e
	}
	services := obj(doc["services"])
	type member struct {
		key   string
		value recoveryObject
	}
	groups := map[string][]member{}
	paths := deployplan.StackMemberPaths{StackID: s.ref.ID, ProjectPath: s.projectPath, EntryPoint: s.entryPoint}
	for _, id := range slices.Sorted(maps.Keys(raw)) {
		inspect, e := stackJSON(raw[id])
		if e != nil {
			return zero, e
		}
		service := text(obj(obj(inspect["Config"])["Labels"])["com.docker.compose.service"])
		iid := capture.evidence.Services[service].ImageID
		image := capture.images[iid]
		if image == nil {
			b, e := s.client.get(ctx, fmt.Sprintf("%s/%d/docker/images/%s/json", s.client.target, s.ref.Endpoint, iid))
			if e != nil {
				return zero, e
			}
			image, e = stackJSON(b)
			if e != nil {
				return zero, e
			}
			capture.images[iid] = image
		}
		live, override, e := deployplan.StackMemberConfiguration(service, obj(services[service]), inspect, image, paths)
		if e != nil {
			return zero, e
		}
		sortKey, e := legacyjson.Sorted(override, true)
		if e != nil {
			return zero, ErrStack
		}
		capture.live[id] = live
		row, e := stackBaselineMember(inspect)
		if e != nil {
			return zero, e
		}
		capture.containers[service] = append(capture.containers[service], row)
		groups[service] = append(groups[service], member{sortKey, override})
	}
	for service, rows := range groups {
		slices.SortFunc(rows, func(a, b member) int { return strings.Compare(a.key, b.key) })
		list := []any{}
		for _, r := range rows {
			list = append(list, r.value)
		}
		capture.overrides[service] = list
	}
	engine, e := s.client.StackEngineIdentity(ctx, s.ref.Endpoint)
	if e != nil {
		return zero, e
	}
	if engine != capture.evidence.Engine {
		return zero, ErrWorkloadChanged
	}
	return capture, nil
}
