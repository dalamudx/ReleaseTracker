package runtimeprobe

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

func TestPortainerBEStackBaseline(t *testing.T) {
	const root = "/data/compose/186"
	const workLabel = "com.docker.compose.project.working_dir"
	const fileLabel = "com.docker.compose.project.config_files"
	id, imageID := strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64)
	material := runtimeconn.Material{Kind: "portainer", Config: recoveryObject{"base_url": "https://fixture.invalid", "endpoint_id": 4}, Secrets: recoveryObject{"api_key": "fixture"}}
	ref := StackRef{4, 186, "fixture"}
	// Saved display metadata is not a substitute for authenticated Stack detail.
	target := recoveryObject{"mode": "portainer_stack", "endpoint_id": 4, "stack_id": 186, "stack_name": "fixture", "project_path": root, "entrypoint": "docker-compose.yml"}
	targets := map[string]string{"web": "nginx:2"}
	key := []byte("fixture")
	capture := func(alias, version string, trustedDetail bool) deployplan.Evidence {
		t.Helper()
		dir := root + "/" + version
		fake := stackIdentityWire(func(r *http.Request) (*http.Response, error) {
			if r.Method != "GET" || r.URL.Host != "fixture.invalid" || r.Header.Get("X-API-Key") != "fixture" {
				t.Fatal("unexpected Portainer request")
			}
			var raw string
			switch r.URL.Path {
			case "/api/stacks/186":
				raw = `{"Id":186,"EndpointId":4,"Name":"fixture","Type":2}`
				if trustedDetail {
					raw = `{"Id":186,"EndpointId":4,"Name":"fixture","Type":2,"ProjectPath":"/data/compose/186","EntryPoint":"docker-compose.yml"}`
				}
			case "/api/stacks/186/file":
				raw = fmt.Sprintf(`{"StackFileContent":"services: {web: {image: '%s'}}"}`, alias)
			case "/api/endpoints/4/docker/info":
				raw = `{"ID":"engine"}`
			case "/api/endpoints/4/docker/containers/json":
				raw = fmt.Sprintf(`[{"Id":%q}]`, id)
			case "/api/endpoints/4/docker/containers/" + id + "/json":
				raw = fmt.Sprintf(`{"Id":%q,"Image":%q,"HostConfig":{},"Config":{"Image":%q,"Labels":{"com.docker.compose.project":"fixture","com.docker.compose.service":"web",%q:%q,%q:%q}}}`, id, imageID, alias, workLabel, dir, fileLabel, dir+"/docker-compose.yml")
			case "/api/endpoints/4/docker/images/" + imageID + "/json":
				raw = fmt.Sprintf(`{"Id":%q,"Config":{}}`, imageID)
			default:
				t.Fatalf("unexpected route %s", r.URL.Path)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(raw))}, nil
		})
		p, err := newPortainer(material, fake)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		plan, err := p.ReviewStackImages(t.Context(), ref, targets)
		if err != nil {
			t.Fatal(err)
		}
		c, err := plan.captureConfiguration(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		labels := obj(obj(c.live[id])["config"])["Labels"]
		if obj(labels)[workLabel] != dir || obj(labels)[fileLabel] != dir+"/docker-compose.yml" {
			t.Fatal("raw paths were lost from live evidence")
		}
		ev, err := deployplan.StackAdmissionEvidence(material, target, c.observed, c.desired, c.live, c.overrides, recoveryObject{"engine_id": c.evidence.Engine}, targets, nil, nil, key)
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}
	pre := capture("nginx:1", "v1", true)
	post := capture("nginx:2", "v2", true)
	if *pre.DesiredHash != *post.ConfigurationHash {
		t.Fatal("generated path version changed the post-update baseline")
	}
	withoutDetail := capture("nginx:2", "v2", false)
	if *post.ConfigurationHash == *withoutDetail.ConfigurationHash {
		t.Fatal("unverified display metadata was used to normalize labels")
	}
	payload := deployplan.Object{"config_identity": "fixture"}
	fingerprint := func(ev deployplan.Evidence) string {
		t.Helper()
		review, err := deployplan.ReviewTask(1, payload, ev)
		if err != nil {
			t.Fatal(err)
		}
		return review.Fingerprint
	}
	previousPaths := capture("nginx:2", "v1", true)
	if *post.DesiredHash != *previousPaths.DesiredHash || fingerprint(post) == fingerprint(previousPaths) {
		t.Fatal("approval fingerprint must still bind the raw live paths")
	}
}
