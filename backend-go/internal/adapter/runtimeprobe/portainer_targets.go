package runtimeprobe

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// DiscoverTargets opens a read-only client for the selected runtime.
func DiscoverTargets(ctx context.Context, m runtimeconn.Material, namespace *string) ([]map[string]any, error) {
	if m.Kind != "portainer" || namespace != nil {
		return nil, runtimeconn.ErrMaterial
	}
	p, e := NewPortainer(m)
	if e != nil {
		return nil, e
	}
	defer p.Close()
	return p.StackTargets(ctx)
}

// StackTargets lists display metadata only; inclusion is not authorization to mutate a stack.
func (p *Portainer) StackTargets(ctx context.Context) ([]map[string]any, error) {
	if p.endpointID <= 0 {
		return nil, ErrStack
	}
	base := strings.TrimSuffix(p.target, "/endpoints") + "/stacks"
	query := fmt.Sprintf("?endpointId=%d", p.endpointID)
	body, e := p.get(ctx, base+query)
	if e != nil {
		return nil, e
	}
	entries, e := portainerList(body)
	if e != nil {
		return nil, e
	}
	out := []map[string]any{}
	for _, entry := range entries {
		row := obj(entry)
		kind := row["Type"]
		if kind == nil {
			kind = row["type"]
		}
		typ := portainerText(kind, true)
		if typ == nil || (*typ != "2" && !strings.EqualFold(*typ, "standalone")) {
			continue
		}
		id := portainerID(portainerOr(row["Id"], row["id"]))
		name := portainerText(portainerOr(row["Name"], row["name"]), false)
		endpoint := portainerID(portainerOr(row["EndpointId"], row["endpointId"]))
		if id == 0 || name == nil || (endpoint != 0 && endpoint != p.endpointID) {
			continue
		}
		raw, e := p.stackDisplayFile(ctx, fmt.Sprintf("%s/%d/file%s", base, id, query))
		if e != nil {
			return nil, e
		}
		services := stackDisplayServices(raw)
		slices.SortStableFunc(services, func(a, b stackServiceDisplay) int { return strings.Compare(a.Service, b.Service) })
		ref := map[string]any{"mode": "portainer_stack", "endpoint_id": p.endpointID, "stack_id": id, "stack_name": *name, "stack_type": "standalone", "services": services, "service_count": len(services)}
		for key, values := range map[string][]string{"entrypoint": {"EntryPoint", "entryPoint", "entrypoint"}, "project_path": {"ProjectPath", "projectPath", "project_path"}} {
			var value any
			for _, alias := range values {
				value = portainerOr(value, row[alias])
			}
			if s := portainerText(value, false); s != nil {
				ref[key] = *s
			}
		}
		var image *string
		for _, svc := range services {
			if svc.Image == nil {
				continue
			}
			if image != nil && *image != *svc.Image {
				image = nil
				break
			}
			image = svc.Image
		}
		out = append(out, map[string]any{"runtime_type": "portainer", "name": *name, "image": image, "target_ref": ref})
	}
	return out, nil
}
