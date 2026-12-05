package runtimeprobe

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"
)

func TestReleasedWorkloadPlan(t *testing.T) {
	file := os.Getenv("RT_WORKLOAD_CASES")
	if file == "" {
		t.Skip("requires workload-plan released oracle")
	}
	b, e := os.ReadFile(file)
	if e != nil {
		t.Fatal(e)
	}
	var cases []struct {
		Label, Service, Image string
		Observed              json.RawMessage
		Same, Issue           bool
		Markers               map[string]string
		Body                  map[string]any
	}
	if json.Unmarshal(b, &cases) != nil || len(cases) != 10 {
		t.Fatal("incomplete workload oracle")
	}
	for _, c := range cases {
		t.Run(c.Label, func(t *testing.T) {
			var obj struct{ Kind string }
			if e := json.Unmarshal(c.Observed, &obj); e != nil {
				t.Fatal(e)
			}
			resource := map[string]string{"Deployment": "deployments", "StatefulSet": "statefulsets", "DaemonSet": "daemonsets"}[obj.Kind]
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/prefix/apis/apps/v1/namespaces/allowed/"+resource+"/fixture" || r.Header.Get("Authorization") != "Bearer fixture-a" {
					t.Error("wrong workload request")
				}
				w.Write(c.Observed)
			}))
			defer srv.Close()
			m := kubeMaterial(t, srv, "a", "")
			m.Config["namespace"] = "allowed"
			k, e := NewKubernetes(m)
			if e != nil {
				t.Fatal(e)
			}
			defer k.Close()
			w, e := k.Workload(t.Context(), WorkloadRef{Namespace: "allowed", Kind: obj.Kind, Name: "fixture", AllowNeverPullOverride: c.Label == "never-pull"})
			var payload map[string]any
			if e == nil {
				if c.Label == "never-pull" {
					closed := w
					closed.Ref.AllowNeverPullOverride = false
					if patch, err := closed.ImagePatch(map[string]WorkloadImage{c.Service: {Image: c.Image, RefreshSameTag: true}}, c.Markers); err != ErrNeverPullOverride || patch != nil {
						t.Fatal("disabled binding permitted a Never override", err)
					}
				}
				payload, e = w.ImagePatch(map[string]WorkloadImage{c.Service: {Image: c.Image, RefreshSameTag: !c.Same}}, c.Markers)
			}
			if (e != nil) != c.Issue {
				t.Fatalf("different review disposition: %v", e)
			}
			var got map[string]any
			raw, e := json.Marshal(payload)
			if e != nil || json.Unmarshal(raw, &got) != nil || !reflect.DeepEqual(got, c.Body) {
				t.Fatal("patch differs", string(raw), c.Body)
			}
		})
	}
}
func TestWorkloadDoesNotInventRefresh(t *testing.T) {
	w := Workload{UID: "fixture", ResourceVersion: "22", Containers: []ContainerImage{{Name: "web", Image: "nginx:1", ImagePullPolicy: "Never"}}}
	if p, e := w.ImagePatch(map[string]WorkloadImage{"web": {Image: "nginx:1"}}, nil); p != nil || e != nil {
		t.Fatal("an unchanged reference without an explicit refresh must not change policy")
	}
}
func TestWorkloadNamespaceFence(t *testing.T) {
	k := &Kubernetes{namespaces: []string{"one"}}
	for _, ref := range []WorkloadRef{{Namespace: "two", Kind: "Deployment", Name: "app"}, {Namespace: "one", Kind: "Pod", Name: "app"}, {Namespace: "one", Kind: "StatefulSet"}, {Namespace: "one", Kind: "Deployment", Name: "app/child"}} {
		if _, e := k.workloadPath(ref); e == nil {
			t.Fatal(ref)
		}
	}
}
