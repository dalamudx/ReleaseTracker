package runtimeprobe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"gopkg.in/yaml.v3"
	"io"
	"maps"
	"reflect"
	"slices"
	"strings"
)

var ErrStack = errors.New("invalid_portainer_stack_evidence")

type StackRef struct {
	Endpoint, ID int64
	Name         string
}

// StackReview contains private Compose and environment configuration. The declarative image diff is not native container identity, a write permit, or readiness proof.
type StackReview struct {
	client            *Portainer
	ref               StackRef
	original, patched string
	env               []any
	changed           []string
	selected          int // Each selected service is validated against this Compose document.
	labels            map[string]any

	projectPath, entryPoint string
}

func (StackReview) String() string              { return "private Portainer stack review" }
func (s StackReview) GoString() string          { return s.String() }
func (s StackReview) ChangedServices() []string { return slices.Clone(s.changed) }
func (p *Portainer) ReviewStackImages(ctx context.Context, ref StackRef, images map[string]string) (StackReview, error) {
	if ref.Endpoint <= 0 || ref.Endpoint != p.endpointID || ref.ID <= 0 || strings.TrimSpace(ref.Name) == "" {
		return StackReview{}, ErrStack
	}
	base := strings.TrimSuffix(p.target, "/endpoints") + fmt.Sprintf("/stacks/%d", ref.ID)
	query := fmt.Sprintf("?endpointId=%d", ref.Endpoint)
	detail := func() (map[string]any, error) {
		raw, e := p.get(ctx, base+query)
		if e != nil {
			return nil, e
		}
		var m map[string]any
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if d.Decode(&m) != nil || m == nil || d.Decode(new(any)) != io.EOF {
			return nil, ErrStack
		}
		typeValue := portainerOr(m["Type"], m["type"])
		if portainerID(portainerOr(m["Id"], m["id"])) != ref.ID || portainerID(portainerOr(m["EndpointId"], m["endpointId"])) != ref.Endpoint || portainerOr(m["Name"], m["name"]) != ref.Name || !(portainerID(typeValue) == 2 || typeValue == "standalone") {
			return nil, ErrStack
		}
		// Never turn an unreadable environment into an empty one in a Stack PUT.
		if v := m["Env"]; v != nil {
			if _, ok := v.([]any); !ok {
				return nil, ErrStack
			}
		}
		for _, key := range []string{"GitConfig", "gitConfig"} {
			if git, ok := m[key].(map[string]any); ok && (text(git["URL"]) != "" || text(git["url"]) != "") {
				return nil, ErrStack
			}
		}
		return m, nil
	}
	before, e := detail()
	if e != nil {
		return StackReview{}, e
	}
	b, e := p.get(ctx, base+"/file"+query)
	if e != nil {
		return StackReview{}, e
	}
	var file map[string]any
	if json.Unmarshal(b, &file) != nil {
		return StackReview{}, ErrStack
	}
	var raw string
	for _, key := range []string{"StackFileContent", "stackFileContent", "FileContent", "fileContent"} {
		if s := text(file[key]); s != "" {
			raw = s
			break
		}
	}
	plan, e := stackImages(raw, images)
	if e != nil {
		return StackReview{}, e
	}
	after, e := detail()
	if e != nil {
		return StackReview{}, e
	}
	if !reflect.DeepEqual(before, after) {
		return StackReview{}, ErrStack
	}
	plan.ref = ref
	plan.client = p
	plan.env, _ = before["Env"].([]any)
	if plan.env == nil {
		plan.env = []any{}
	}
	plan.labels = obj(portainerOr(before["Labels"], before["labels"]))
	plan.projectPath = text(before["ProjectPath"])
	plan.entryPoint = text(before["EntryPoint"])
	return plan, nil
}

// Mark only a fully selected deployment, never a preview or historical restore.
func (s *StackReview) markDeployment(owner map[string]string) error {
	if e := s.requireWholeStack(); e != nil {
		return e
	}
	if len(owner) != 4 || owner["releasetracker.io/managed-by"] == "" || owner["releasetracker.io/target-id"] == "" || owner["releasetracker.io/schema"] != "1" || owner["releasetracker.io/deployment-id"] == "" {
		return ErrStack
	}
	var doc map[string]any
	if yaml.Unmarshal([]byte(s.patched), &doc) != nil {
		return ErrStack
	}
	for _, item := range obj(doc["services"]) {
		svc := obj(item)
		if svc == nil {
			return ErrStack
		}
		labels := obj(svc["labels"])
		if labels == nil {
			labels = map[string]any{}
			items, ok := svc["labels"].([]any)
			if !ok && svc["labels"] != nil {
				return ErrStack
			}
			for _, item := range items {
				label, ok := item.(string)
				k, v, _ := strings.Cut(label, "=")
				if !ok || k == "" {
					return ErrStack
				}
				labels[k] = v
			}
		}
		for k, v := range owner {
			labels[k] = v
		}
		svc["labels"] = labels
	}
	b, e := yaml.Marshal(doc)
	if e != nil {
		return ErrStack
	}
	s.patched = string(b)
	return nil
}
func stackImages(raw string, images map[string]string) (StackReview, error) {
	var doc map[string]any
	d := yaml.NewDecoder(strings.NewReader(raw))
	if d.Decode(&doc) != nil || doc == nil || d.Decode(new(any)) != io.EOF {
		return StackReview{}, ErrStack
	}
	services, ok := doc["services"].(map[string]any)
	if !ok {
		return StackReview{}, ErrStack
	}
	plan := StackReview{original: raw, patched: raw, selected: len(images)}
	for _, name := range slices.Sorted(maps.Keys(images)) {
		svc, ok := services[name].(map[string]any)
		next := strings.TrimSpace(images[name])
		if !ok || name == "" || next == "" {
			return StackReview{}, ErrStack
		}
		if strings.TrimSpace(text(svc["image"])) == next {
			continue
		}
		svc = maps.Clone(svc)
		svc["image"] = next
		services[name] = svc
		plan.changed = append(plan.changed, name)
	}
	if len(plan.changed) > 0 {
		b, e := yaml.Marshal(doc)
		if e != nil {
			return StackReview{}, ErrStack
		}
		plan.patched = string(b)
	}
	return plan, nil
}
