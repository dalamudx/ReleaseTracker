package runtimeprobe

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestPodArtifactEvidence(t *testing.T) {
	var pod recoveryObject
	if e := json.NewDecoder(strings.NewReader(`{"metadata":{"namespace":"fixture","uid":"uid","resourceVersion":"1"},"spec":{"containers":[{"name":"web","image":"repo:tag"}]},"status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}],"containerStatuses":[{"name":"web","ready":true,"state":{"running":{}},"imageID":"repo@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}}`)).Decode(&pod); e != nil {
		t.Fatal(e)
	}
	expected, e := workloadArtifactGroups(recoveryObject{"template": recoveryObject{"spec": pod["spec"]}})
	if e != nil {
		t.Fatal(e)
	}
	out, e := podArtifactImages("fixture", pod, expected)
	if e != nil || out["containers"]["web"] != "repo@sha256:"+strings.Repeat("a", 64) {
		t.Fatal(out, e)
	}
	status := obj(obj(pod["status"])["containerStatuses"].([]any)[0])
	status["imageID"] = "sha256:" + strings.Repeat("a", 64)
	if _, e := podArtifactImages("fixture", pod, expected); e != ErrArtifactEvidence {
		t.Fatal("bare runtime ID admitted", e)
	}
	entries := obj(pod["spec"])["containers"].([]any)
	obj(pod["spec"])["initContainers"] = entries
	if _, e := workloadArtifactGroups(recoveryObject{"template": recoveryObject{"spec": pod["spec"]}}); e != ErrArtifactEvidence {
		t.Fatal("duplicate group name admitted", e)
	}
}

func TestReleasedKubeArtifacts(t *testing.T) {
	path := os.Getenv("RT_KUBE_ARTIFACTS")
	if path == "" {
		t.Skip("requires kube-artifacts oracle")
	}
	f, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	var rows []struct {
		Label            string
		Pod              recoveryObject
		Expected, Images workloadImageGroups
		Error            bool
	}
	d := json.NewDecoder(f)
	d.UseNumber()
	if e := d.Decode(&rows); e != nil || len(rows) != 18 {
		t.Fatal(e, len(rows))
	}
	for _, row := range rows {
		t.Run(row.Label, func(t *testing.T) {
			got, e := podArtifactImages("fixture", row.Pod, row.Expected)
			if (e != nil) != row.Error || !reflect.DeepEqual(got, row.Images) {
				t.Fatal("released Pod proof differs", got, e)
			}
		})
	}
}
