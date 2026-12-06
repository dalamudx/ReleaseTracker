package recovery

import "encoding/json"

// SameStackTarget requires a standalone snapshot from the same endpoint and Stack.
func SameStackTarget(ref, snapshot Object) bool {
	name, _ := ref["stack_name"].(string)
	if name == "" || snapshot["stack_name"] != name || ref["mode"] != "portainer_stack" || ref["stack_type"] != "standalone" || snapshot["runtime_type"] != "portainer" || snapshot["stack_type"] != "standalone" {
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
	id := liveIdentity(Object{"runtime_type": "portainer", "endpoint_id": ref["endpoint_id"], "stack_id": ref["stack_id"], "stack_name": ref["stack_name"]}, nil)
	return Comparison{id, NormalizeConfiguration(current), NormalizeConfiguration(desired)}
}

func (c Comparison) coversBoundStack(executor Object) bool {
	bindings, _ := executor["service_bindings"].([]any)
	if len(bindings) == 0 || c.identity["runtime_type"] != "portainer" {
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
