package runtimeprobe

import (
	"context"
	"net/url"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
)

// ReadEngineArtifact inspects local image IDs captured from the bound containers. It never pulls a tag.
func (e *Engine) ReadEngineArtifact(ctx context.Context, selected, channel deployplan.Object, service, current, target string, running []string) (deployplan.Object, error) {
	records := map[string]deployplan.SSHImageRecord{}
	inspect := func(ref string) (deployplan.SSHImageRecord, error) {
		var r deployplan.SSHImageRecord
		err := e.getJSON(ctx, strings.TrimSuffix(e.target, "/version")+"/images/"+url.PathEscape(ref)+"/json", &r)
		if err == ErrMissing {
			return r, nil
		}
		return r, err
	}
	first := ""
	for _, id := range running {
		hex := strings.TrimPrefix(id, "sha256:")
		if !nativeContainerID.MatchString(hex) {
			continue
		}
		id = "sha256:" + hex
		if _, ok := records[id]; ok {
			continue
		}
		if first == "" {
			first = id
		}
		r, err := inspect(id)
		if err != nil {
			return nil, err
		}
		records[id] = r
	}
	proof, err := deployplan.EngineArtifactProof(selected, channel, service, current, target, running, records, first)
	if err != nil || proof["same_artifact"] != true {
		return proof, err
	}
	r, err := inspect(target)
	if err != nil {
		return nil, err
	}
	proof["same_artifact"] = strings.TrimPrefix(r.ID, "sha256:") == strings.TrimPrefix(first, "sha256:")
	return proof, nil
}
