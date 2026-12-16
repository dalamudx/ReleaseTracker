package executormgmt

import "strings"

const redacted = "***REDACTED***"

func SensitiveSnapshotKey(key string) bool {
	key = strings.ToLower(key)
	switch key {
	case "password", "secret", "token", "api_key", "apikey", "access_token", "refresh_token", "client_secret", "private_key", "authorization", "auth", "cookie", "set-cookie", "bearer":
		return true
	}
	for _, suffix := range []string{"_password", "_token", "_secret", "_key", "_api_key", "_auth"} {
		if strings.HasSuffix(key, suffix) {
			return true
		}
	}
	return false
}

func redactWalk(node any, environment bool) any {
	switch v := node.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, value := range v {
			if SensitiveSnapshotKey(key) {
				out[key] = redacted
				continue
			}
			k := strings.ToLower(key)
			out[key] = redactWalk(value, k == "env" || k == "environment" || k == "env_vars" || k == "environment_variables")
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			if text, ok := item.(string); ok && environment {
				if name, _, found := strings.Cut(text, "="); found && SensitiveSnapshotKey(name) {
					out[i] = name + "=" + redacted
					continue
				}
			}
			out[i] = redactWalk(item, false)
		}
		return out
	default:
		return node
	}
}

func redactHelmValues(node any) {
	switch v := node.(type) {
	case map[string]any:
		for key, value := range v {
			if key == "secret" {
				continue
			}
			switch value.(type) {
			case map[string]any, []any:
				redactHelmValues(value)
			default:
				if v["secret"] == true {
					v[key] = redacted
				}
			}
		}
	case []any:
		for _, value := range v {
			redactHelmValues(value)
		}
	}
}

// RedactSnapshot returns an independent public view, never a recovery payload.
func RedactSnapshot(data map[string]any, runtime string) map[string]any {
	// Walk after runtime-specific masking, since Helm's boolean secret marker is itself SensitiveSnapshotKey.
	copy := cloneSnapshot(data).(map[string]any)
	if copy["mode"] == "helm_release" {
		for _, key := range []string{"helm_configuration", "release"} {
			if _, ok := copy[key]; ok {
				copy[key] = redacted
			}
		}
	}
	if runtime == "portainer" || runtime == "kubernetes" {
		delete(copy, "runtime_connection")
		delete(copy, "deployment_environment")
	}
	if runtime == "portainer" {
		if env, ok := copy["env"].([]any); ok {
			for _, item := range env {
				if entry, ok := item.(map[string]any); ok {
					if name, ok := entry["name"].(string); ok && SensitiveSnapshotKey(name) {
						if _, exists := entry["value"]; exists {
							entry["value"] = redacted
						}
					}
				}
			}
		}
	}
	if runtime == "kubernetes" {
		if _, ok := copy["helm_configuration"]; ok {
			copy["helm_configuration"] = map[string]any{"values": redacted, "manifest": redacted}
		}
		if resources, ok := copy["resources"].([]any); ok {
			for _, item := range resources {
				if resource, ok := item.(map[string]any); ok && resource["kind"] == "Secret" {
					for _, key := range []string{"data", "stringData"} {
						if values, ok := resource[key].(map[string]any); ok {
							for name := range values {
								values[name] = redacted
							}
						}
					}
				}
			}
		}
		if values, ok := copy["values"].(map[string]any); ok {
			redactHelmValues(values)
		}
	}
	return redactWalk(copy, false).(map[string]any)
}

func cloneSnapshot(node any) any {
	switch v := node.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, value := range v {
			out[key] = cloneSnapshot(value)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, value := range v {
			out[i] = cloneSnapshot(value)
		}
		return out
	default:
		return node
	}
}
