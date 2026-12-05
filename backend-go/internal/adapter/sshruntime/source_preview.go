package sshruntime

import (
	"crypto/sha256"
	"encoding/hex"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/legacyjson"
	"maps"
	"path"
	"slices"
	"unicode/utf8"
)

func fileHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}
func list(v []string) []any {
	r := make([]any, len(v))
	for i, s := range v {
		r[i] = s
	}
	return r
}

// SourcePreview reviews ordered Compose files and dotenv inputs. A missing implicit .env is evidence too; the public review contains only hashes and selected images.
func (p ComposeProject) SourcePreview(inputs map[string]*string, rendered map[string]any, targets map[string]string, process map[string]string) (LiteralImagePlan, map[string]any, error) {
	if p.Strategy == "override" {
		return p.overridePreview(inputs, rendered, targets)
	}
	var bad LiteralImagePlan
	if _, e := p.ProjectArgs(false); e != nil || p.Strategy != "source" {
		return bad, nil, errImagePlan
	}
	abs := func(s string) string {
		if path.IsAbs(s) {
			return path.Clean(s)
		}
		return path.Join(p.Dir, s)
	}
	src := abs(p.Config[0])
	env := p.Env
	if len(env) == 0 {
		if path.Dir(src) != path.Clean(p.Dir) {
			return bad, nil, errImagePlan
		}
		env = []string{".env"}
	}
	if len(inputs) != len(p.Config)+len(env) {
		return bad, nil, errImagePlan
	}
	for _, k := range []string{"COMPOSE_ENV_FILES", "COMPOSE_DISABLE_ENV_FILE"} {
		if _, ok := process[k]; ok {
			return bad, nil, errImagePlan
		}
	}
	var sources, observed []envInput
	hashes := map[string]any{}
	for i, name := range append(projectPaths(p.Dir, p.Config), env...) {
		f := abs(name)
		value, ok := inputs[f]
		if !ok || value == nil && (i < len(p.Config) || len(p.Env) != 0) {
			return bad, nil, errImagePlan
		}
		if value == nil {
			hashes[f] = nil
		} else {
			if len(*value) > 1<<20 || !utf8.ValidString(*value) {
				return bad, nil, errImagePlan
			}
			hashes[f] = fileHash(*value)
			if i < len(p.Config) {
				sources = append(sources, envInput{f, *value})
			} else {
				observed = append(observed, envInput{f, *value})
			}
		}
	}
	plan, e := planSourceImages(sources, rendered, targets, observed, process)
	if e != nil {
		return bad, nil, e
	}
	return p.publicImagePlan(inputs, rendered, targets, hashes, plan)
}
func (p ComposeProject) publicImagePlan(inputs map[string]*string, rendered map[string]any, targets map[string]string, hashes map[string]any, plan LiteralImagePlan) (LiteralImagePlan, map[string]any, error) {
	var bad LiteralImagePlan
	services := []any{}
	for _, s := range slices.Sorted(maps.Keys(targets)) {
		services = append(services, map[string]any{"service": s, "current_image": rendered["services"].(map[string]any)[s].(map[string]any)["image"], "target_image": targets[s]})
	}
	files := []any{}
	if before := inputs[plan.file]; before == nil || plan.staged != *before {
		files = append(files, map[string]any{"path": plan.file, "before_sha256": hashes[plan.file], "after_sha256": fileHash(plan.staged)})
	}
	summary := map[string]any{"tool": p.Tool, "write_strategy": p.Strategy, "services": services, "files": files}
	identity := maps.Clone(summary)
	identity["target"] = p.model()
	identity["inputs"] = hashes
	raw, e := legacyjson.Sorted(identity, false)
	if e != nil {
		return bad, nil, errImagePlan
	}
	summary["plan_id"] = fileHash(raw)
	summary["requires_recreate"] = true
	return plan, summary, nil
}
