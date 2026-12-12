package deployplan

import "testing"

func TestDockerComposeWrites(t *testing.T) {
	b := ServiceCoordinate{Selection: "replace_tag_on_current_image", Reference: "tag", Tag: "next"}
	bindings := BoundServices{"api": b, "worker": b}
	ev := Evidence{Recovery: "compose_config", Configuration: Object{"current_services": Object{"api": "app:old", "worker": "app:next"}}, VersionEvidence: []Object{{"service": "worker", "same_artifact": true}, {"service": "api", "same_artifact": true}}}
	writes, err := DockerComposeWrites(bindings, ev)
	if err != nil || len(writes) != 1 || writes["api"].Tag != "next" {
		t.Fatal("a reference change still requires writing", err)
	}
	ev.VersionEvidence[0]["same_artifact"] = false
	writes, err = DockerComposeWrites(bindings, ev)
	if err != nil || len(writes) != 2 {
		t.Fatal("a mutable tag is not proof", err)
	}
	delete(ev.Configuration["current_services"].(Object), "worker")
	if partial, err := DockerComposeWrites(bindings, ev); err == nil || partial != nil {
		t.Fatal("missing target accepted")
	}
}
