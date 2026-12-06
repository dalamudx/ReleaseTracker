package sshruntime

import (
	"context"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/pkg/sftp"
	"maps"
	"slices"
	"strings"
)

// Read the same private evidence for a preview or a lock-held deployment.
func (s *preparedSource) read(ctx context.Context, target runtimeconn.Material, ref map[string]any, want runtimeconn.SSHProjectOwner, key []byte, bindings deployplan.BoundServices, admission *deployplan.Evidence, fs *sftp.Client, c *Connection) error {
	p, owner, review := s.project, s.owner, &s.review
	if len(key) == 0 {
		return errProject
	}
	if p.Discovery != "" {
		observed := discoverProjects(c.probeCommand)
		if err := p.verifyDiscovery(observed); err != nil {
			return err
		}
		engine := "docker"
		if strings.HasPrefix(p.Tool, "podman") {
			engine = "podman"
		}
		if observed.EngineKeys[engine] != want.RuntimeKey {
			return errIdentity
		}
	}
	cwd := "cd " + quoteArg(owner.Directory) + " && "
	before, rendered, process, e := readOwnedRender(p, owner, want, fs, c)
	if e != nil {
		return e
	}
	sv, _ := rendered["services"].(map[string]any)
	current := map[string]string{}
	for name := range bindings {
		row, _ := sv[name].(map[string]any)
		current[name], _ = row["image"].(string)
	}
	targets, e := bindings.Resolve(current)
	if e != nil {
		return e
	}
	engine := "docker"
	if strings.HasPrefix(p.Tool, "podman") {
		engine = "podman"
	}
	k, e := c.RuntimeIdentity(ctx, engine)
	if e != nil || k != owner.RuntimeKey {
		return errIdentity
	}
	var plan LiteralImagePlan
	plan, review.Summary, review.Evidence, e = p.ReviewSource(key, before, rendered, targets, process)
	if e == nil && admission != nil {
		proofs, markers := []deployplan.Object{}, []deployplan.Object{}
		names := slices.Sorted(maps.Keys(bindings))
		byRank := map[int]deployplan.Object{}
		read := func(args []string) (string, error) {
			for i, v := range args {
				args[i] = quoteArg(v)
			}
			return c.readCommand(cwd + strings.Join(args, " "))
		}
		for _, name := range names {
			row, _ := sv[name].(map[string]any)
			marker := deployplan.Object{}
			switch vals := row["labels"].(type) {
			case map[string]any:
				for k, v := range vals {
					if s, ok := v.(string); ok {
						marker[k] = s
					}
				}
			case []any:
				for _, v := range vals {
					if s, ok := v.(string); ok {
						k, val, cut := strings.Cut(s, "=")
						if cut && k != "" {
							marker[k] = val
						}
					}
				}
			}
			markers = append(markers, marker)
			if len(bindings[name].Proofs) == 0 {
				continue
			}
			ids, records, e := runningSSHArtifacts(engine, p.Project, name, read)
			if e != nil {
				return e
			}
			for _, sub := range bindings[name].Proofs {
				v, e := deployplan.SSHArtifactProof(sub.Selected, sub.Channel, name, current[name], targets[name], ids, records)
				if e != nil {
					return e
				}
				byRank[sub.Rank] = v
			}
		}
		for _, i := range slices.Sorted(maps.Keys(byRank)) {
			proofs = append(proofs, byRank[i])
		}
		*admission, e = deployplan.SSHAdmissionEvidence(target, ref, p.model(), current, review.Evidence, markers, proofs)
		if e == nil {
			admission.ConfigurationDiff = sshImageDiff(current, targets)
		}
	}
	s.inputs, s.plan, s.rendered, s.current, s.targets = before, plan, rendered, current, targets
	return e
}
