package sshruntime

import (
	"encoding/json"
	"regexp"
	"strings"
)

var nativeID = regexp.MustCompile(`^[0-9a-f]{64}$`)

type nativeContainer struct {
	ID, Image    string
	RestartCount *int
	safeState    map[string]any
	Config       struct {
		Labels      map[string]string
		Image       string
		Healthcheck struct{ Test []string }
	}
	State struct {
		Status                            string
		Running, Paused, Restarting, Dead bool
		Health, Healthcheck               *struct{ Status string }
	}
}

func serviceContainerIDs(engine, project, service string, read func([]string) (string, error)) (map[string]bool, error) {
	if read == nil || engine != "docker" && engine != "podman" || !projectName.MatchString(project) || !serviceName.MatchString(service) {
		return nil, errIdentity
	}
	ids := map[string]bool{}
	for _, label := range []string{"com.docker.compose.project", "io.podman.compose.project"} {
		out, e := read([]string{engine, "ps", "--all", "--no-trunc", "--filter", "label=" + label + "=" + project, "--filter", "label=com.docker.compose.service=" + service, "--format", "{{.ID}}"})
		if e != nil {
			return nil, e
		}
		for _, id := range strings.Fields(out) {
			if !nativeID.MatchString(id) {
				return nil, errIdentity
			}
			ids[id] = true
			if len(ids) > 64 {
				return nil, errIdentity
			}
		}
	}
	return ids, nil
}
func inspectServiceContainer(engine, project, service, id string, read func([]string) (string, error)) (nativeContainer, error) {
	var zero nativeContainer
	raw, e := read([]string{engine, "inspect", id})
	if e != nil {
		return zero, e
	}
	var rows []nativeContainer
	if json.Unmarshal([]byte(raw), &rows) != nil || len(rows) != 1 || rows[0].ID != id {
		return zero, errIdentity
	}
	r := rows[0]
	l := r.Config.Labels
	docker, podman := l["com.docker.compose.project"], l["io.podman.compose.project"]
	if docker == "" && podman == "" || docker != "" && docker != project || podman != "" && podman != project || l["com.docker.compose.service"] != service || strings.EqualFold(l["com.docker.compose.oneoff"], "true") {
		return zero, errIdentity
	}
	var states []struct{ State map[string]json.RawMessage }
	if json.Unmarshal([]byte(raw), &states) != nil {
		return zero, errIdentity
	}
	r.safeState = map[string]any{}
	for _, k := range []string{"Running", "Status", "Dead"} {
		if b, ok := states[0].State[k]; ok {
			var v any
			if json.Unmarshal(b, &v) != nil {
				return zero, errIdentity
			}
			if k == "Status" {
				if _, ok := v.(string); !ok {
					return zero, errIdentity
				}
			} else if _, ok := v.(bool); !ok {
				return zero, errIdentity
			}
			r.safeState[k] = v
		}
	}
	for _, k := range []string{"Health", "Healthcheck"} {
		if b, ok := states[0].State[k]; ok {
			var h map[string]json.RawMessage
			if json.Unmarshal(b, &h) != nil {
				return zero, errIdentity
			}
			if h != nil {
				var status *string
				if v, ok := h["Status"]; ok && json.Unmarshal(v, &status) != nil {
					return zero, errIdentity
				}
				r.safeState[k] = map[string]any{"Status": status}
			}
		}
	}
	return r, nil
}
func verifyNativeReplicas(engine, project, service, image string, count int, requireHealth bool, read func([]string) (string, error)) (bool, error) {
	if !nativeID.MatchString(strings.TrimPrefix(image, "sha256:")) || count < 1 || count > 64 {
		return false, errIdentity
	}
	ids, e := serviceContainerIDs(engine, project, service, read)
	if e != nil {
		return false, e
	}
	if len(ids) != count {
		return false, nil
	}
	for id := range ids {
		r, e := inspectServiceContainer(engine, project, service, id, read)
		if e != nil {
			return false, e
		}
		s := r.State
		if strings.TrimPrefix(r.Image, "sha256:") != strings.TrimPrefix(image, "sha256:") || !s.Running || s.Status != "running" || s.Paused || s.Dead || s.Restarting {
			return false, nil
		}
		if requireHealth && s.Health == nil && s.Healthcheck == nil || s.Health != nil && s.Health.Status != "healthy" || s.Healthcheck != nil && s.Healthcheck.Status != "healthy" {
			return false, nil
		}
	}
	return true, nil
}
