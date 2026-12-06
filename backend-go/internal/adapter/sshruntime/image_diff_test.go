package sshruntime

import (
	"fmt"
	"strings"
	"testing"
)

func TestSSHImageDiff(t *testing.T) {
	for _, name := range []string{"web", "AUTH", "api_token", "environment", "a~/b"} {
		t.Run(name, func(t *testing.T) {
			v := sshImageDiff(map[string]string{name: "nginx:1", "peer": "private"}, map[string]string{name: "nginx:2"})
			lines := v["lines"].([]any)
			masked := name == "AUTH" || name == "api_token" || name == "environment"
			if len(lines) != 2 || v["truncated"] != false {
				t.Fatal(v)
			}
			for i, raw := range lines {
				line := raw.(map[string]any)
				value := fmt.Sprintf(`"nginx:%d"`, i+1)
				if masked {
					value = "[REDACTED]"
				}
				path := "/compose/services/" + strings.ReplaceAll(strings.ReplaceAll(name, "~", "~0"), "/", "~1") + "/image"
				if line["value"] != value || line["redacted"] != masked || line["path"] != path {
					t.Fatal(line)
				}
			}
		})
	}
	for _, secret := range []string{"https://user:password@registry.test/x", "Bearer private", "-----BEGIN PRIVATE KEY-----"} {
		v := sshImageDiff(map[string]string{"web": secret}, map[string]string{"web": "nginx:2"})
		if v["lines"].([]any)[0].(map[string]any)["value"] != "[REDACTED]" {
			t.Fatal("embedded secret disclosed")
		}
	}
	if v := sshImageDiff(map[string]string{"web": "nginx:1"}, map[string]string{"web": "nginx:1"}); len(v["lines"].([]any)) != 0 || v["truncated"] != false {
		t.Fatal(v)
	}
	for _, n := range []int{500, 501} {
		current, targets := map[string]string{}, map[string]string{}
		for i := 0; i < n; i++ {
			name := fmt.Sprintf("s%03d", i)
			current[name] = "x:1"
			targets[name] = "x:2"
		}
		v := sshImageDiff(current, targets)
		if len(v["lines"].([]any)) != 1000 || v["truncated"] != (n > 500) {
			t.Fatal("line limit")
		}
	}
	v := sshImageDiff(map[string]string{"web": "x:1"}, map[string]string{"web": strings.Repeat("界", 4097)})
	if v["truncated"] != true || len([]rune(v["lines"].([]any)[1].(map[string]any)["value"].(string))) != 4097 {
		t.Fatal("value limit")
	}
}
