package runtimeprobe

import (
	"context"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"regexp"
	"slices"
	"strings"
)

func (k *Kubernetes) targetNamespace(requested *string) (string, error) {
	ns := ""
	if requested != nil {
		ns = strings.TrimSpace(*requested)
	}
	if ns == "" {
		switch len(k.namespaces) {
		case 0:
			return "", deployenv.ErrNoConfiguredNamespace
		case 1:
			ns = k.namespaces[0]
		default:
			return "", deployenv.ErrSelectNamespace
		}
	}
	if !slices.Contains(k.namespaces, ns) || len(ns) > 63 || !label.MatchString(ns) {
		return "", deployenv.ErrOutsideNamespace
	}
	return ns, nil
}

// WorkloadTargets lists workload and Helm binding candidates, not deployment evidence.
func (k *Kubernetes) WorkloadTargets(ctx context.Context, requested *string, metadata func(context.Context, string, string) map[string]string) ([]map[string]any, error) {
	ns, e := k.targetNamespace(requested)
	if e != nil {
		return nil, e
	}
	out := []map[string]any{}
	ordinary := []map[string]any{}
	type releaseKey struct{ namespace, name string }
	groups := map[releaseKey][]workloadDocument{}
	keys := []releaseKey{}
	for _, kind := range []string{"Deployment", "StatefulSet", "DaemonSet"} {
		var list struct{ Items []workloadDocument }
		if e = k.getJSON(ctx, fmt.Sprintf("/apis/apps/v1/namespaces/%s/%ss", ns, strings.ToLower(kind)), &list); e != nil {
			return nil, e
		}
		if list.Items == nil {
			return nil, ErrResponse
		}
		for _, doc := range list.Items {
			m := doc.Metadata
			if m.Name == "" || m.Namespace != "" && m.Namespace != ns {
				return nil, ErrResponse
			}
			doc.Kind = kind
			release := strings.TrimSpace(m.Annotations["meta.helm.sh/release-name"])
			if release != "" && m.Labels["app.kubernetes.io/managed-by"] == "Helm" {
				rns := strings.TrimSpace(m.Annotations["meta.helm.sh/release-namespace"])
				if rns == "" {
					rns = ns
				}
				key := releaseKey{rns, release}
				if _, ok := groups[key]; !ok {
					keys = append(keys, key)
				}
				groups[key] = append(groups[key], doc)
				continue
			}
			services := []map[string]string{}
			for _, c := range doc.Spec.Template.Spec.Containers {
				if strings.TrimSpace(c.Name) != "" && strings.TrimSpace(c.Image) != "" {
					services = append(services, map[string]string{"service": c.Name, "image": c.Image})
				}
			}
			if len(services) == 0 {
				continue
			}
			var image any
			if len(services) == 1 {
				image = services[0]["image"]
			}
			ref := map[string]any{"mode": "kubernetes_workload", "namespace": ns, "kind": kind, "name": m.Name, "services": services, "service_count": len(services)}
			ordinary = append(ordinary, map[string]any{"deployment_environment_type": "kubernetes", "name": strings.ToLower(kind) + "/" + m.Name, "target_ref": ref, "image": image})
		}
	}
	slices.SortFunc(keys, func(a, b releaseKey) int {
		if a.namespace != b.namespace {
			return strings.Compare(a.namespace, b.namespace)
		}
		return strings.Compare(a.name, b.name)
	})
	for _, key := range keys {
		group := groups[key]
		chart, version := SplitDisplayChart(strings.TrimSpace(group[0].Metadata.Labels["helm.sh/chart"]))
		app := ""
		refs := make([]map[string]string, 0, len(group))
		for _, d := range group {
			if app == "" {
				app = strings.TrimSpace(d.Metadata.Labels["app.kubernetes.io/version"])
			}
			refs = append(refs, map[string]string{"kind": d.Kind, "name": d.Metadata.Name})
		}
		slices.SortFunc(refs, func(a, b map[string]string) int {
			if a["kind"] != b["kind"] {
				return strings.Compare(a["kind"], b["kind"])
			}
			return strings.Compare(a["name"], b["name"])
		})
		ref := map[string]any{"mode": "helm_release", "namespace": key.namespace, "release_name": key.name, "workloads": refs, "service_count": len(refs)}
		var observed map[string]string
		if metadata != nil && slices.Contains(k.namespaces, key.namespace) {
			observed = metadata(ctx, key.namespace, key.name)
		}
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		for field, value := range map[string]string{"chart_name": chart, "chart_version": version, "app_version": app} {
			if observed[field] != "" {
				value = observed[field]
			}
			if value != "" {
				ref[field] = value
			}
		}
		out = append(out, map[string]any{"deployment_environment_type": "kubernetes", "name": "helm/" + key.name, "target_ref": ref, "image": nil})
	}
	return append(out, ordinary...), nil
}

var chartName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

const semNumber = `(?:0|[1-9][0-9]*)`
const semID = `(?:` + semNumber + `|[0-9]*[A-Za-z-][0-9A-Za-z-]*)`

var chartVersion = regexp.MustCompile(`^v?` + semNumber + `\.` + semNumber + `\.` + semNumber + `(?:-` + semID + `(?:\.` + semID + `)*)?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)

// SplitDisplayChart accepts an unambiguous chart-SemVer pair; a bare name is useful only for a workload label.
func SplitDisplayChart(s string) (name, version string) {
	if !strings.Contains(s, "-") {
		return s, ""
	}
	for i, c := range s {
		if c == '-' && chartName.MatchString(s[:i]) && chartVersion.MatchString(s[i+1:]) {
			if name != "" {
				return "", ""
			}
			name, version = s[:i], s[i+1:]
		}
	}
	return
}
