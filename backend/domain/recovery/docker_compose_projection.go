package recovery

// CompareEngineCompose projects configuration for review. It never selects a write target.
func CompareEngineCompose(kind string, live, saved Object) (Comparison, error) {
	project, _ := saved["project"].(string)
	if (kind != "docker" && kind != "podman") || project == "" || live["project"] != project {
		return Comparison{}, ErrReview
	}
	projectGroup := func(group Object) (Object, Object, error) {
		rows, _ := group["snapshots"].([]any)
		if group["deployment_environment_type"] != kind || group["mode"] != "docker_compose" || len(rows) == 0 {
			return nil, nil, ErrReview
		}
		containers := Object{}
		members := make([]any, 0, len(rows))
		podBacked := false
		for _, raw := range rows {
			row, _ := raw.(Object)
			name, _ := row["container_name"].(string)
			if row["deployment_environment_type"] != kind || name == "" || containers[name] != nil {
				return nil, nil, ErrReview
			}
			config, err := ProjectEngineContainer(row)
			if err != nil {
				return nil, nil, err
			}
			containers[name] = config
			members = append(members, LiveIdentity(row, nil))
			if pod, _ := row["pod_id"].(string); kind == "podman" && pod != "" {
				podBacked = true
			}
		}
		config := Object{"containers": containers}
		if podBacked {
			pod, err := ComposePodConfiguration(rows)
			if err != nil {
				return nil, nil, err
			}
			config["pod"] = NormalizeConfiguration(pod)
		}
		identity := LiveIdentity(group, nil)
		identity["members"] = members
		return config, identity, nil
	}
	observed, identity, err := projectGroup(live)
	if err != nil {
		return Comparison{}, err
	}
	desired, _, err := projectGroup(saved)
	if err != nil {
		return Comparison{}, err
	}
	if kind == "docker" {
		captured := desired["containers"].(Object)
		for name, config := range observed["containers"].(Object) {
			if _, exists := captured[name]; !exists {
				captured[name] = config
			}
		}
	}
	return Comparison{identity, observed, desired}, nil
}

func CompareDockerCompose(live, saved Object) (Comparison, error) {
	return CompareEngineCompose("docker", live, saved)
}
