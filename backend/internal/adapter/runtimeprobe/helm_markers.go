package runtimeprobe

import (
	"context"
	"encoding/json"
	"maps"
	"net/url"
	"slices"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"
)

// HelmMarkers reads workload ownership metadata, never Secret payloads or Pod templates.
func (k *Kubernetes) HelmMarkers(ctx context.Context, namespace, release string) ([]map[string]any, error) {
	if len(namespace) > 63 || !slices.Contains(k.namespaces, namespace) || !label.MatchString(namespace) || len(release) > 53 || len(validation.IsDNS1123Subdomain(release)) != 0 {
		return nil, ErrWorkload
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	markers := []map[string]any{}
	for _, resource := range []string{"deployments", "statefulsets", "daemonsets"} {
		next, version := "", ""
		seen, tokens := map[string]bool{}, map[string]bool{}
		for {
			query := url.Values{"limit": {"128"}}
			if next != "" {
				query.Set("continue", next)
			}
			var out struct {
				Kind, APIVersion string
				Metadata         struct {
					ResourceVersion, Continue string
					RemainingItemCount        *int64
				}
				Items json.RawMessage
			}
			if e := k.getAs(ctx, "/apis/apps/v1/namespaces/"+namespace+"/"+resource+"?"+query.Encode(), "application/json;as=PartialObjectMetadataList;g=meta.k8s.io;v=v1", &out); e != nil {
				return nil, e
			}
			var items []struct {
				Metadata struct {
					UID, Name, Namespace string
					Labels, Annotations  map[string]string
				}
			}
			// The metadata-only API may encode an empty collection as null; a missing items field is not inventory.
			if len(out.Items) == 0 || json.Unmarshal(out.Items, &items) != nil {
				return nil, ErrWorkload
			}
			meta := out.Metadata
			if out.Kind != "PartialObjectMetadataList" || out.APIVersion != "meta.k8s.io/v1" || len(items) > 128 || meta.ResourceVersion == "" || version != "" && version != meta.ResourceVersion || meta.Continue == "" && meta.RemainingItemCount != nil && *meta.RemainingItemCount != 0 {
				return nil, ErrWorkload
			}
			version = meta.ResourceVersion
			for _, row := range items {
				m := row.Metadata
				if m.Namespace != namespace || m.Name == "" || m.UID == "" || seen[m.UID] {
					return nil, ErrWorkload
				}
				seen[m.UID] = true
				if m.Annotations["meta.helm.sh/release-name"] != release && m.Labels["app.kubernetes.io/instance"] != release {
					continue
				}
				values := maps.Clone(m.Annotations)
				if values == nil {
					values = map[string]string{}
				}
				maps.Copy(values, m.Labels)
				marker := map[string]any{}
				for name, value := range values {
					marker[name] = value
				}
				markers = append(markers, marker)
			}
			if meta.Continue == "" {
				break
			}
			if tokens[meta.Continue] {
				return nil, ErrWorkload
			}
			next, tokens[meta.Continue] = meta.Continue, true
		}
	}
	if len(markers) == 0 {
		markers = append(markers, map[string]any{})
	}
	return markers, nil
}
