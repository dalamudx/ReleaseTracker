package runtimeprobe

import (
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/readiness"
	"strings"
)

type recoveryInitSpec struct{ Name, Image, RestartPolicy string }
type recoveryInitStatus struct {
	Name, ImageID string
	Ready         bool
	State         struct {
		Running    *struct{}
		Terminated *struct{ ExitCode *int }
	}
}

// Init images have no independent container-source binding. A bare config ID, another repository lookup or a Ready main container cannot stand in for their manifest proof.
func checkRecoveryInit(saved map[string]string, spec []recoveryInitSpec, status []recoveryInitStatus) string {
	if len(spec) != len(saved) || len(status) != len(saved) {
		return readiness.ImageUnverified
	}
	rows := map[string]recoveryInitStatus{}
	for _, s := range status {
		rows[s.Name] = s
	}
	seen := map[string]bool{}
	for _, s := range spec {
		expected, ok := saved[s.Name]
		r, present := rows[s.Name]
		if !ok || !present || seen[s.Name] || s.Image != expected || !pinnedRecoveryImage(expected) {
			return readiness.ImageUnverified
		}
		seen[s.Name] = true
		_, dg, _ := strings.Cut(expected, "@")
		_, actual, found := strings.Cut(strings.TrimPrefix(r.ImageID, "docker-pullable://"), "@")
		if !found || actual != dg {
			return readiness.ImageUnverified
		}
		if s.RestartPolicy == "Always" {
			if !r.Ready || r.State.Running == nil {
				return "Init sidecar not ready"
			}
		} else if r.State.Terminated == nil || r.State.Terminated.ExitCode == nil || *r.State.Terminated.ExitCode != 0 {
			return "Init container did not complete"
		}
	}
	return ""
}
