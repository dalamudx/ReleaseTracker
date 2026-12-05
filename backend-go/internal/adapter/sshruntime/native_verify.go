package sshruntime

import (
	"encoding/json"
	"regexp"
	"strings"
)

var nativeID = regexp.MustCompile(`^[0-9a-f]{64}$`)

// verifyNativeReplicas checks the configured replica count and immutable image ID for one selected service. It does not treat the current value of a mutable tag as proof of a past image.
func verifyNativeReplicas(engine, project, service, image string, count int, requireHealth bool, read func([]string) (string, error)) (bool, error) {
	if read == nil || engine != "docker" && engine != "podman" || !projectName.MatchString(project) || !serviceName.MatchString(service) || !nativeID.MatchString(strings.TrimPrefix(image, "sha256:")) || count < 1 || count > 64 {
		return false, errIdentity
	}
	ids := map[string]bool{}
	for _, label := range []string{"com.docker.compose.project", "io.podman.compose.project"} {
		out, e := read([]string{engine, "ps", "--all", "--no-trunc", "--filter", "label=" + label + "=" + project, "--filter", "label=com.docker.compose.service=" + service, "--format", "{{.ID}}"})
		if e != nil {
			return false, e
		}
		for _, id := range strings.Fields(out) {
			if !nativeID.MatchString(id) {
				return false, errIdentity
			}
			ids[id] = true
			if len(ids) > 64 {
				return false, errIdentity
			}
		}
	}
	if len(ids) != count {
		return false, nil
	}
	for id := range ids {
		raw, e := read([]string{engine, "inspect", id})
		if e != nil {
			return false, e
		}
		var rows []struct {
			ID, Image string
			Config    struct{ Labels map[string]string }
			State     struct {
				Status                            string
				Running, Paused, Restarting, Dead bool
				Health, Healthcheck               *struct{ Status string }
			}
		}
		if json.Unmarshal([]byte(raw), &rows) != nil || len(rows) != 1 || rows[0].ID != id {
			return false, errIdentity
		}
		r := rows[0]
		l := r.Config.Labels
		docker, podman := l["com.docker.compose.project"], l["io.podman.compose.project"]
		if docker == "" && podman == "" || docker != "" && docker != project || podman != "" && podman != project || l["com.docker.compose.service"] != service || strings.EqualFold(l["com.docker.compose.oneoff"], "true") {
			return false, errIdentity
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
