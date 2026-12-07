package recovery

// CompareDockerCompose projects configuration for review. It never selects a write target.
func CompareDockerCompose(live, saved Object) (Comparison, error) {
	project, _ := saved["project"].(string)
	if project == "" || live["project"] != project {
		return Comparison{}, ErrReview
	}
	containers := func(group Object) (Object, Object, error) {
		rows, _ := group["snapshots"].([]any)
		if group["runtime_type"] != "docker" || group["mode"] != "docker_compose" || len(rows) == 0 {
			return nil, nil, ErrReview
		}
		out := Object{}
		members := make([]any, 0, len(rows))
		for _, raw := range rows {
			row, _ := raw.(Object)
			name, _ := row["container_name"].(string)
			if row["runtime_type"] != "docker" || name == "" || out[name] != nil {
				return nil, nil, ErrReview
			}
			config, e := ProjectEngineContainer(row)
			if e != nil {
				return nil, nil, e
			}
			out[name] = config
			members = append(members, LiveIdentity(row, nil))
		}
		identity := LiveIdentity(group, nil)
		identity["members"] = members
		return out, identity, nil
	}
	observed, identity, e := containers(live)
	if e != nil {
		return Comparison{}, e
	}
	desired, _, e := containers(saved)
	if e != nil {
		return Comparison{}, e
	}
	for name, config := range observed {
		if _, exists := desired[name]; !exists {
			desired[name] = config
		}
	}
	return Comparison{identity, Object{"containers": observed}, Object{"containers": desired}}, nil
}
