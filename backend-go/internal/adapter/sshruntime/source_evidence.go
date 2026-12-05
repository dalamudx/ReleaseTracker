package sshruntime

import (
	"bytes"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"path"
)

type SourceEvidence = runtimeconn.SSHSourceEvidence

func (p ComposeProject) model() map[string]any {
	var id any
	if p.Discovery != "" {
		id = p.Discovery
	}
	return map[string]any{"working_dir": path.Clean(p.Dir), "project": p.Project, "config_files": list(p.Config), "env_files": list(p.Env), "profiles": list(p.Profiles), "tool": p.Tool, "mode": "ssh_compose", "discovery_id": id, "write_strategy": p.Strategy}
}

// ReviewSource derives authorization evidence and the public summary from the same inputs. The public plan_id alone does not cover non-image values resolved by Compose.
func (p ComposeProject) ReviewSource(key []byte, inputs SourceInputs, rendered map[string]any, targets, process map[string]string) (LiteralImagePlan, map[string]any, SourceEvidence, error) {
	var no LiteralImagePlan
	var zero SourceEvidence
	plan, summary, e := p.SourcePreview(inputs.files, rendered, targets, process)
	if e != nil {
		return no, nil, zero, e
	}
	var desired map[string]any
	d := json.NewDecoder(bytes.NewReader(plan.expected))
	d.UseNumber()
	if e = d.Decode(&desired); e != nil {
		return no, nil, zero, errImagePlan
	}
	current := recovery.NormalizeConfiguration(map[string]any{"compose": rendered})
	want := recovery.NormalizeConfiguration(map[string]any{"compose": desired})
	files := map[string]any{}
	for path, v := range inputs.files {
		if v == nil {
			files[path] = nil
		} else {
			files[path] = *v
		}
	}
	var proof SourceEvidence
	proof.State, e = deployplan.ProtectedState(key, map[string]any{"files": files, "configuration": current, "target": p.model()})
	if e != nil {
		return no, nil, zero, e
	}
	proof.Current, e = deployplan.ConfigurationHash(key, current)
	if e != nil {
		return no, nil, zero, e
	}
	proof.Desired, e = deployplan.ConfigurationHash(key, want)
	if e != nil {
		return no, nil, zero, e
	}
	return plan, summary, proof, nil
}
