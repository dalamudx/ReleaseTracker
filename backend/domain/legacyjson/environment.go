package legacyjson

import "maps"

// ExecutorV1 preserves the released keys signed by queued deployments and recoveries.
func ExecutorV1(executor map[string]any) map[string]any {
	out := environmentV1(executor)
	if id, ok := out["deployment_environment_id"]; ok {
		out["runtime_connection_id"] = id
		delete(out, "deployment_environment_id")
	}
	return out
}

func environmentV1(value map[string]any) map[string]any {
	out := maps.Clone(value)
	if kind, ok := out["deployment_environment_type"]; ok {
		out["runtime_type"] = kind
		delete(out, "deployment_environment_type")
	}
	return out
}

// EnvironmentV1 maps only the envelope and its direct Compose members, never user configuration.
func EnvironmentV1(value map[string]any, members string) map[string]any {
	out := environmentV1(value)
	if rows, ok := value[members].([]any); ok && len(rows) > 0 {
		items := make([]any, len(rows))
		for i, row := range rows {
			items[i] = row
			if member, ok := row.(map[string]any); ok {
				items[i] = environmentV1(member)
			}
		}
		out[members] = items
	}
	return out
}

// UpgradeSnapshot is applied only after checking integrity against the original bytes.
func UpgradeSnapshot(snapshot map[string]any) bool {
	convert := func(row map[string]any) bool {
		if kind, ok := row["runtime_type"]; ok {
			if _, ambiguous := row["deployment_environment_type"]; ambiguous {
				return false
			}
			row["deployment_environment_type"] = kind
			delete(row, "runtime_type")
		}
		return true
	}
	if !convert(snapshot) {
		return false
	}
	rows, _ := snapshot["snapshots"].([]any)
	for _, row := range rows {
		if member, ok := row.(map[string]any); ok && !convert(member) {
			return false
		}
	}
	return true
}
