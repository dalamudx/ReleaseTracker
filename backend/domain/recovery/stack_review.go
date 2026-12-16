package recovery

import "encoding/json"

// SameStackTarget requires a standalone snapshot from the same endpoint and Stack.
func SameStackTarget(ref, snapshot Object) bool {
	name, _ := ref["stack_name"].(string)
	if name == "" || snapshot["stack_name"] != name || ref["mode"] != "portainer_stack" || ref["stack_type"] != "standalone" || snapshot["deployment_environment_type"] != "portainer" || snapshot["stack_type"] != "standalone" && snapshot["stack_type"] != "standalone_replica" {
		return false
	}
	for _, k := range []string{"endpoint_id", "stack_id"} {
		n, _ := ref[k].(json.Number)
		id, err := n.Int64()
		if err != nil || id <= 0 || snapshot[k] != n {
			return false
		}
	}
	return true
}

// NewStackComparison accepts only parsed Compose documents and the environment read with each document.
func NewStackComparison(ref, current, desired Object) Comparison {
	id := LiveIdentity(Object{"deployment_environment_type": "portainer", "endpoint_id": ref["endpoint_id"], "stack_id": ref["stack_id"], "stack_name": ref["stack_name"]}, nil)
	return Comparison{id, NormalizeConfiguration(current), NormalizeConfiguration(desired)}
}

// Bind the reviewed engine and immutable image IDs without exposing them in the Compose diff.
func NewNativeStackComparison(ref, current, desired, evidence Object) Comparison {
	c := NewStackComparison(ref, current, desired)
	c.identity["native"] = evidence
	return c
}

// The diff exposes only the selected service's image; reviewed native identity and the peer fingerprint are private.
func NewReplicaComparison(ref Object, service string, identity Object, from, to string) Comparison {
	compose := func(image string) Object {
		return Object{"compose": Object{"services": Object{service: Object{"image": image}}}}
	}
	c := NewStackComparison(ref, compose(from), compose(to))
	c.identity["replica"] = identity
	return c
}
func (c Comparison) coversBoundStack(executor Object) bool {
	bindings, _ := executor["service_bindings"].([]any)
	if len(bindings) == 0 || c.identity["deployment_environment_type"] != "portainer" {
		return false
	}
	seen := map[string]bool{}
	for _, binding := range bindings {
		row, _ := binding.(Object)
		name, _ := row["service"].(string)
		if name == "" || seen[name] {
			return false
		}
		seen[name] = true
	}
	for _, side := range []Object{c.current, c.desired} {
		compose, _ := side["compose"].(Object)
		services, _ := compose["services"].(Object)
		if len(seen) != len(services) {
			return false
		}
		for name := range services {
			if !seen[name] {
				return false
			}
		}
	}
	return true
}
