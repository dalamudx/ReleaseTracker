package runtimeprobe

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"strings"
)

func (k *Kubernetes) artifactObject(ctx context.Context, path string) (recoveryObject, error) {
	var raw json.RawMessage
	if e := k.getJSON(ctx, path, &raw); e != nil {
		return nil, e
	}
	var value recoveryObject
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if e := d.Decode(&value); e != nil || value == nil {
		return nil, ErrArtifactEvidence
	}
	return value, nil
}

func artifactOwner(object recoveryObject) (string, string) {
	refs, _ := obj(object["metadata"])["ownerReferences"].([]any)
	uid, kind, count := "", "", 0
	for _, raw := range refs {
		ref := obj(raw)
		if ref["controller"] == true {
			uid, kind, count = text(ref["uid"]), text(ref["kind"]), count+1
		}
	}
	if count != 1 {
		return "", ""
	}
	return uid, kind
}
func completeArtifactList(value recoveryObject) ([]any, error) {
	meta := obj(value["metadata"])
	rows, ok := value["items"].([]any)
	if !ok || len(rows) > 128 || text(meta["resourceVersion"]) == "" || text(meta["continue"]) != "" {
		return nil, ErrArtifactEvidence
	}
	return rows, nil
}
func artifactSpec(spec recoveryObject) recoveryObject {
	spec = maps.Clone(spec)
	tpl := maps.Clone(obj(spec["template"]))
	if tpl != nil {
		meta := maps.Clone(obj(tpl["metadata"]))
		if meta != nil {
			for _, key := range strings.Fields("uid resourceVersion generation creationTimestamp deletionTimestamp deletionGracePeriodSeconds managedFields selfLink") {
				delete(meta, key)
			}
			tpl["metadata"] = meta
		}
		spec["template"] = tpl
	}
	return spec
}
func revisionTemplate(revision recoveryObject) recoveryObject {
	template := maps.Clone(obj(obj(obj(revision["data"])["spec"])["template"]))
	if template == nil {
		return nil
	}
	if directive, ok := template["$patch"]; ok && directive != "replace" {
		return nil
	}
	delete(template, "$patch")
	return obj(artifactSpec(recoveryObject{"template": template})["template"])
}

type artifactController struct {
	uid, kind, label, revision string
	owned                      map[string]bool
}

func (k *Kubernetes) artifactController(ctx context.Context, ref WorkloadRef, live recoveryObject, expected workloadImageGroups, query string) (artifactController, error) {
	var zero artifactController
	uid := text(obj(live["metadata"])["uid"])
	base := "/apis/apps/v1/namespaces/" + ref.Namespace
	valid := func(v recoveryObject) bool {
		m := obj(v["metadata"])
		u, kind := artifactOwner(v)
		return u == uid && kind == ref.Kind && m["namespace"] == ref.Namespace && text(m["uid"]) != "" && m["deletionTimestamp"] == nil
	}
	if ref.Kind == "Deployment" {
		revision := text(obj(obj(live["metadata"])["annotations"])["deployment.kubernetes.io/revision"])
		if revision == "" {
			return zero, ErrArtifactEvidence
		}
		list, e := k.artifactObject(ctx, base+"/replicasets"+query)
		if e != nil {
			return zero, e
		}
		rows, e := completeArtifactList(list)
		if e != nil {
			return zero, e
		}
		owned := map[string]bool{}
		var selected recoveryObject
		for _, raw := range rows {
			row := obj(raw)
			u, kind := artifactOwner(row)
			if u != uid || kind != ref.Kind {
				continue
			}
			m := obj(row["metadata"])
			owned[text(m["uid"])] = true
			if obj(m["annotations"])["deployment.kubernetes.io/revision"] == revision {
				if selected != nil {
					return zero, ErrArtifactEvidence
				}
				selected = row
			}
		}
		if !valid(selected) {
			return zero, ErrArtifactEvidence
		}
		images, e := workloadArtifactGroups(obj(selected["spec"]))
		if e != nil || !reflect.DeepEqual(images, expected) {
			return zero, ErrArtifactEvidence
		}
		m := obj(selected["metadata"])
		hash := text(obj(m["labels"])["pod-template-hash"])
		if hash == "" {
			return zero, ErrArtifactEvidence
		}
		return artifactController{text(m["uid"]), "ReplicaSet", "pod-template-hash", hash, owned}, nil
	}
	if ref.Kind == "StatefulSet" {
		name := text(obj(live["status"])["updateRevision"])
		if name == "" || strings.ContainsAny(name, "/?#%") {
			return zero, ErrArtifactEvidence
		}
		revision, e := k.artifactObject(ctx, base+"/controllerrevisions/"+name)
		if e != nil {
			return zero, e
		}
		if !valid(revision) || obj(revision["metadata"])["name"] != name || !reflect.DeepEqual(revisionTemplate(revision), obj(live["spec"])["template"]) {
			return zero, ErrArtifactEvidence
		}
		return artifactController{uid, ref.Kind, "controller-revision-hash", name, map[string]bool{uid: true}}, nil
	}
	if ref.Kind != "DaemonSet" {
		return zero, ErrArtifactEvidence
	}
	list, e := k.artifactObject(ctx, base+"/controllerrevisions"+query)
	if e != nil {
		return zero, e
	}
	rows, e := completeArtifactList(list)
	if e != nil {
		return zero, e
	}
	var selected recoveryObject
	for _, raw := range rows {
		row := obj(raw)
		u, kind := artifactOwner(row)
		if u == uid && kind == ref.Kind && revisionTemplate(row) == nil {
			return zero, ErrArtifactEvidence
		}
		if u == uid && kind == ref.Kind && reflect.DeepEqual(revisionTemplate(row), obj(live["spec"])["template"]) {
			if selected != nil {
				return zero, ErrArtifactEvidence
			}
			selected = row
		}
	}
	if !valid(selected) {
		return zero, ErrArtifactEvidence
	}
	m := obj(selected["metadata"])
	name := text(m["name"])
	if !strings.HasPrefix(name, ref.Name+"-") {
		return zero, ErrArtifactEvidence
	}
	hash := strings.TrimPrefix(name, ref.Name+"-")
	if hash == "" {
		return zero, ErrArtifactEvidence
	}
	for _, key := range []string{"controller.kubernetes.io/hash", "controller-revision-hash"} {
		if value, ok := obj(m["labels"])[key]; ok && value != hash {
			return zero, ErrArtifactEvidence
		}
	}
	return artifactController{uid, ref.Kind, "controller-revision-hash", hash, map[string]bool{uid: true}}, nil
}
