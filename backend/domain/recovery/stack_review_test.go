package recovery

import (
	"encoding/json"
	"maps"
	"testing"
)

func TestStackReviewScope(t *testing.T) {
	ref := Object{"mode": "portainer_stack", "endpoint_id": json.Number("1"), "stack_id": json.Number("2"), "stack_name": "app", "stack_type": "standalone"}
	snap := maps.Clone(ref)
	snap["deployment_environment_type"] = "portainer"
	if !SameStackTarget(ref, snap) {
		t.Fatal("rejected selected Stack")
	}
	for k, v := range (Object{"stack_id": json.Number("3"), "endpoint_id": "1", "stack_name": nil, "stack_type": "swarm", "deployment_environment_type": "docker"}) {
		other := maps.Clone(snap)
		other[k] = v
		if SameStackTarget(ref, other) {
			t.Errorf("accepted mismatched %s", k)
		}
	}
	doc := func(names ...string) Object {
		services := Object{}
		for _, name := range names {
			services[name] = Object{"image": "example:old"}
		}
		return Object{"compose": Object{"services": services}}
	}
	for _, tc := range []struct {
		name          string
		before, after Object
		bound         []string
		ok            bool
	}{
		{"full", doc("api", "worker"), doc("worker", "api"), []string{"api", "worker"}, true},
		{"unbound live service", doc("api", "worker"), doc("api"), []string{"api"}, false},
		{"unbound saved service", doc("api"), doc("api", "worker"), []string{"api"}, false},
		{"rebind", doc("api"), doc("api"), []string{"worker"}, false},
		{"duplicate", doc("api"), doc("api"), []string{"api", "api"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bindings := []any{}
			for _, s := range tc.bound {
				bindings = append(bindings, Object{"service": s})
			}
			c := NewStackComparison(ref, tc.before, tc.after)
			d, err := c.Review([]byte("fixture"), Object{"target_ref": ref, "deployment_environment_type": "portainer", "service_bindings": bindings}, Object{}, snap, 1)
			if (d.Fingerprint != nil) != tc.ok || (err == nil) != tc.ok {
				t.Fatal("unexpected authority", err)
			}
		})
	}
}
