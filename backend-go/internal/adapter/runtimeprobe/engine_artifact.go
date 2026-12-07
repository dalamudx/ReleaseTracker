package runtimeprobe

import (
	"context"
	"net/url"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
)

func (e *Engine) localImageRecord(ctx context.Context, ref string) (deployplan.SSHImageRecord, error) {
	var r deployplan.SSHImageRecord
	err := e.getJSON(ctx, strings.TrimSuffix(e.target, "/version")+"/images/"+url.PathEscape(ref)+"/json", &r)
	if err == ErrMissing {
		return r, nil
	}
	return r, err
}

// ReadEngineArtifact inspects local image IDs captured from the bound containers. It never pulls a tag.
func (e *Engine) ReadEngineArtifact(ctx context.Context, selected, channel deployplan.Object, service, current, target string, running []string) (deployplan.Object, error) {
	records := map[string]deployplan.SSHImageRecord{}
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
		r, err := e.localImageRecord(ctx, id)
		if err != nil {
			return nil, err
		}
		records[id] = r
	}
	return e.confirmEngineArtifact(ctx, selected, channel, service, current, target, running, records, first)
}

func (e *Engine) confirmEngineArtifact(ctx context.Context, selected, channel deployplan.Object, service, current, target string, running []string, records map[string]deployplan.SSHImageRecord, first string) (deployplan.Object, error) {
	proof, err := deployplan.EngineArtifactProof(selected, channel, service, current, target, running, records, first)
	if err != nil || proof["same_artifact"] != true {
		return proof, err
	}
	r, err := e.localImageRecord(ctx, target)
	if err != nil {
		return nil, err
	}
	proof["same_artifact"] = strings.TrimPrefix(r.ID, "sha256:") == strings.TrimPrefix(first, "sha256:")
	return proof, nil
}
