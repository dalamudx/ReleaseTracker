package runtimeprobe

import "testing"

func TestComposeReviewMemberOrdering(t *testing.T) {
	member := func(service, name, depends string) map[string]any {
		return map[string]any{"compose_service": service, "container_name": name, "create_config": map[string]any{"labels": map[string]any{"com.docker.compose.depends_on": depends}}}
	}
	api := member("api", "a", "cache:service_started:false,external")
	cache1, cache2 := member("cache", "c1", ""), member("cache", "c2", "")
	worker := member("worker", "w", "")
	worker["host_config"] = map[string]any{"Links": []any{"/a:/w/alias"}}
	check := func(want string) {
		t.Helper()
		names := ""
		for _, raw := range orderedComposeMembers([]map[string]any{cache2, worker, api, cache1}) {
			names += text(obj(raw)["container_name"])
		}
		if names != want {
			t.Fatalf("order %s, want %s", names, want)
		}
	}
	check("c1c2aw")
	cache2["host_config"] = map[string]any{"NetworkMode": "container:a"}
	check("ac1c2w")
}
