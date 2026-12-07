package runtimeprobe

import (
	"context"
	"encoding/json"
	"errors"
	domain "github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"regexp"
	"slices"
	"strings"
)

var ErrNamespace = errors.New("namespace_not_configured")
var ErrWorkload = errors.New("invalid_workload_identity")
var ErrNeverPullOverride = errors.New("refreshing this tag requires enabling the Never-to-Always override in the executor binding")
var label = regexp.MustCompile(`^[a-z0-9](?:[-a-z0-9]*[a-z0-9])?$`)

type WorkloadRef struct {
	Namespace, Kind, Name  string
	AllowNeverPullOverride bool `json:"allow_never_pull_override,omitempty"`
}

func (k *Kubernetes) workloadPath(ref WorkloadRef) (string, error) {
	if !slices.Contains(k.namespaces, ref.Namespace) || len(ref.Namespace) > 63 || !label.MatchString(ref.Namespace) {
		return "", ErrNamespace
	}
	res := ""
	switch ref.Kind {
	case "Deployment":
		res = "deployments"
	case "DaemonSet":
		res = "daemonsets"
	case "StatefulSet":
		res = "statefulsets"
	default:
		return "", ErrWorkload
	}
	if len(ref.Name) > 253 {
		return "", ErrWorkload
	}
	for _, p := range strings.Split(ref.Name, ".") {
		if len(p) > 63 || !label.MatchString(p) {
			return "", ErrWorkload
		}
	}
	return "/apis/apps/v1/namespaces/" + ref.Namespace + "/" + res + "/" + ref.Name, nil
}

type ContainerImage struct{ Name, Image, ImagePullPolicy string }
type Workload struct {
	Ref                  WorkloadRef
	UID, ResourceVersion string
	Generation           int64
	Containers           []ContainerImage
}

// Workload reads a named resource, not a name-only list row. Keep private spec fields (including container env) out of the image projection.
func (k *Kubernetes) Workload(ctx context.Context, ref WorkloadRef) (Workload, error) {
	p, e := k.workloadPath(ref)
	if e != nil {
		return Workload{}, e
	}
	var raw workloadDocument
	if e = k.getJSON(ctx, p, &raw); e != nil {
		return Workload{}, e
	}
	return raw.project(ref)
}

type workloadDocument struct {
	Status struct {
		CurrentRevision, UpdateRevision                                                                                     string
		DesiredNumberScheduled, UpdatedNumberScheduled, NumberReady, NumberAvailable, NumberUnavailable, NumberMisscheduled int
		ObservedGeneration                                                                                                  int64
		Replicas, ReadyReplicas, UpdatedReplicas, AvailableReplicas, UnavailableReplicas                                    int
		Conditions                                                                                                          []struct{ Type, Status, Reason string }
	}
	APIVersion, Kind string
	Metadata         struct {
		Namespace, Name, UID, ResourceVersion string
		Labels, Annotations                   map[string]string
		Generation                            int64
	}
	Spec struct {
		Replicas       *int
		Strategy       struct{ Type string }
		UpdateStrategy struct {
			Type          string
			RollingUpdate struct{ Partition int }
		}
		Selector struct {
			MatchLabels      map[string]string
			MatchExpressions []json.RawMessage
		}
		Template struct {
			Metadata struct{ Annotations map[string]string }
			Spec     struct{ Containers []ContainerImage }
		}
	}
}

func (raw workloadDocument) project(ref WorkloadRef) (Workload, error) {
	m := raw.Metadata
	if raw.APIVersion != "apps/v1" || raw.Kind != ref.Kind || m.Namespace != ref.Namespace || m.Name != ref.Name || m.UID == "" || m.ResourceVersion == "" || m.Generation < 1 {
		return Workload{}, ErrWorkload
	}
	cs := raw.Spec.Template.Spec.Containers
	if len(cs) == 0 {
		return Workload{}, ErrWorkload
	}
	seen := map[string]bool{}
	for _, c := range cs {
		if c.Name == "" || seen[c.Name] || strings.TrimSpace(c.Image) == "" {
			return Workload{}, ErrWorkload
		}
		seen[c.Name] = true
	}
	return Workload{ref, m.UID, m.ResourceVersion, m.Generation, cs}, nil
}

type WorkloadImage struct {
	Image          string
	RefreshSameTag bool // Set only after a current digest change has been established.
}

// ImagePatch returns a strategic-merge review, never sends it. It requires observed identity even for an unchanged tag with a replaced digest.
func (w Workload) ImagePatch(targets map[string]WorkloadImage, markers map[string]string) (map[string]any, error) {
	if w.UID == "" || w.ResourceVersion == "" {
		return nil, ErrWorkload
	}
	current := map[string]ContainerImage{}
	for _, c := range w.Containers {
		current[c.Name] = c
	}
	names := make([]string, 0, len(targets))
	for s, t := range targets {
		if current[s].Image == "" || strings.TrimSpace(t.Image) == "" {
			return nil, ErrWorkload
		}
		if t.Image != current[s].Image || t.RefreshSameTag {
			names = append(names, s)
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	slices.Sort(names)
	changes := make([]map[string]string, 0, len(names))
	for _, s := range names {
		v := targets[s]
		c := map[string]string{"name": s, "image": v.Image}
		if v.Image == current[s].Image && !strings.Contains(v.Image, "@") && v.RefreshSameTag {
			if current[s].ImagePullPolicy == "Never" && !w.Ref.AllowNeverPullOverride {
				return nil, ErrNeverPullOverride
			}
			c["imagePullPolicy"] = "Always"
		}
		changes = append(changes, c)
	}
	template := map[string]any{"spec": map[string]any{"containers": changes}}
	if len(markers) > 0 {
		for k := range markers {
			switch k {
			case "releasetracker.io/managed-by", "releasetracker.io/target-id", "releasetracker.io/schema", "releasetracker.io/deployment-id":
			default:
				return nil, domain.ErrMaterial
			}
		}
		template["metadata"] = map[string]any{"annotations": markers}
	}
	return map[string]any{"metadata": map[string]string{"uid": w.UID, "resourceVersion": w.ResourceVersion}, "spec": map[string]any{"template": template}}, nil
}
