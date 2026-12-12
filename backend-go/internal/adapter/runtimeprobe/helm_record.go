package runtimeprobe

import (
	"context"
	"k8s.io/apimachinery/pkg/util/validation"
	"slices"
	"strconv"
)

// Helm's secrets driver reuses revision numbers after uninstall/install. Fetch only the metadata of the bound, numbered release record, not its private release payload.
func (k *Kubernetes) HelmRecordUID(ctx context.Context, ns, name string, revision int) (string, error) {
	return k.helmRecordUID(ctx, ns, name, revision, false)
}

func (k *Kubernetes) helmRecordUID(ctx context.Context, ns, name string, revision int, deployed bool) (string, error) {
	if len(ns) > 63 || !slices.Contains(k.namespaces, ns) || !label.MatchString(ns) || len(name) > 53 || len(validation.IsDNS1123Subdomain(name)) != 0 || revision < 1 {
		return "", ErrWorkload
	}
	rev := strconv.Itoa(revision)
	key := "sh.helm.release.v1." + name + ".v" + rev
	var out struct {
		Kind, APIVersion string
		Metadata         struct {
			Name, Namespace, UID string
			Labels               map[string]string
		}
	}
	if e := k.getAs(ctx, "/api/v1/namespaces/"+ns+"/secrets/"+key, "application/json;as=PartialObjectMetadata;g=meta.k8s.io;v=v1", &out); e != nil {
		return "", e
	}
	m := out.Metadata
	if deployed && m.Labels["status"] != "deployed" {
		return "", ErrWorkloadChanged
	}
	if out.Kind != "PartialObjectMetadata" || out.APIVersion != "meta.k8s.io/v1" || m.Name != key || m.Namespace != ns || m.UID == "" || m.Labels["name"] != name || m.Labels["owner"] != "helm" || m.Labels["version"] != rev {
		return "", ErrWorkload
	}
	return m.UID, nil
}
