package runtimeprobe

import (
	"context"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	pool "github.com/dalamudx/ReleaseTracker/backend-go/usecase/runtimeconn"
)

// ContainerAdmissionReader never pulls or starts a container; the task owns the selected coordinate.
func ContainerAdmissionReader(clients *pool.Pool[*Engine], executor int64) deployplan.ServiceAdmissionRead {
	return func(ctx context.Context, m runtimeconn.Material, ref deployplan.Object, key []byte, bindings deployplan.BoundServices) (deployplan.Evidence, error) {
		var v containerSample
		err := clients.UseReviewed(ctx, executor, m, func(ctx context.Context, e *Engine) error {
			var err error
			v, err = e.containerAdmission(ctx, m, ref, key, bindings)
			return err
		})
		return v.evidence, err
	}
}
func (e *Engine) containerAdmission(ctx context.Context, m runtimeconn.Material, ref deployplan.Object, key []byte, bindings deployplan.BoundServices) (containerSample, error) {
	if (m.Kind == "docker" || m.Kind == "podman") && ref["mode"] == "docker_compose" {
		return e.composeAdmission(ctx, m, ref, key, bindings)
	}
	b, ok := bindings[""]
	if !ok || len(bindings) != 1 || ref["mode"] != "container" {
		return containerSample{}, deployplan.ErrEvidence
	}
	return e.reviewContainer(ctx, ref, func(c, snap map[string]any) (deployplan.Evidence, error) {
		var zero deployplan.Evidence
		image := text(snap["image"])
		target, err := deployplan.ServiceImage(image, b.SourceImage, b.Registry, b.Tag, b.Digest, b.Selection, b.Reference)
		if err != nil {
			return zero, err
		}
		id := text(obj(snap["recovery_evidence"])["image_id"])
		r, err := e.localImageRecord(ctx, id)
		if err != nil {
			return zero, err
		}
		if strings.TrimPrefix(r.ID, "sha256:") != strings.TrimPrefix(id, "sha256:") {
			return zero, ErrResponse
		}
		var digest *string
		for _, v := range append([]string{text(c["ImageDigest"]), text(c["Digest"])}, r.RepoDigests...) {
			d := strings.ToLower(strings.TrimSpace(v))
			d = d[strings.LastIndexByte(d, '@')+1:]
			if pinnedDigest.MatchString(d) {
				digest = &d
				break
			}
		}
		markers := []deployplan.Object{}
		if labels := engineComposeLabels(c, m.Kind == "podman"); len(labels) > 0 {
			markers = append(markers, labels)
		}
		proofs := []deployplan.Object{}
		for _, s := range b.Proofs {
			p, err := e.confirmEngineArtifact(ctx, s.Selected, s.Channel, "", image, target, []string{id}, map[string]deployplan.SSHImageRecord{id: r}, id)
			if err != nil {
				return zero, err
			}
			proofs = append(proofs, p)
		}
		return deployplan.ContainerAdmissionEvidence(m, ref, snap, target, digest, markers, proofs, key)
	})
}
