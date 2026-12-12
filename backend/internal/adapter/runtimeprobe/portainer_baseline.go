package runtimeprobe

// Native health output and arbitrary labels must never be copied to a durable task.
func stackBaselineMember(inspect recoveryObject) (recoveryObject, error) {
	cfg := obj(inspect["Config"])
	labels := obj(cfg["Labels"])
	markers := recoveryObject{}
	for _, k := range []string{"releasetracker.io/managed-by", "releasetracker.io/target-id", "releasetracker.io/schema", "releasetracker.io/deployment-id"} {
		if v, ok := labels[k].(string); ok {
			markers[k] = v
		}
	}
	state := obj(inspect["State"])
	safe := recoveryObject{}
	for _, k := range []string{"Running", "Dead"} {
		if v, ok := state[k]; ok {
			if _, ok := v.(bool); !ok {
				return nil, ErrStack
			}
			safe[k] = v
		}
	}
	if v, ok := state["Status"]; ok {
		if _, ok := v.(string); !ok {
			return nil, ErrStack
		}
		safe["Status"] = v
	}
	for _, k := range []string{"Health", "Healthcheck"} {
		if h := obj(state[k]); h != nil {
			v := h["Status"]
			if v != nil {
				if _, ok := v.(string); !ok {
					return nil, ErrStack
				}
			}
			safe[k] = recoveryObject{"Status": v}
		}
	}
	test, _ := obj(cfg["Healthcheck"])["Test"].([]any)
	return recoveryObject{"id": inspect["Id"], "image_id": inspect["Image"], "image": cfg["Image"], "markers": markers, "state": safe, "restart_count": inspect["RestartCount"], "healthcheck_configured": len(test) > 0 && test[0] != "NONE"}, nil
}
