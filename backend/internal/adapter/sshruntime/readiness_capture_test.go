package sshruntime

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestReadinessCapture(t *testing.T) {
	id := strings.Repeat("a", 64)
	for _, mode := range []string{"health", "healthcheck", "no-health", "missing-state", "empty", "wrong-project", "duplicates", "invalid-scale"} {
		t.Run(mode, func(t *testing.T) {
			svc := map[string]any{"image": "nginx:1", "deploy": map[string]any{"replicas": json.Number("2")}}
			if mode == "invalid-scale" {
				svc["scale"] = true
			}
			render := map[string]any{"services": map[string]any{"b": svc, "a": map[string]any{"image": "private-unbound"}}}
			names := []string{"b"}
			if mode == "duplicates" {
				names = append(names, "b")
			}
			read := func(a []string) (string, error) {
				if a[1] == "ps" {
					if mode == "empty" {
						return "", nil
					}
					if !strings.Contains(strings.Join(a, " "), "service=b") {
						t.Fatal("read unbound service")
					}
					return id, nil
				}
				state := map[string]any{"Running": true, "Status": "running", "Dead": false, "Error": "private-error", "Health": map[string]any{"Status": "healthy", "Log": []any{"private-log"}}}
				config := map[string]any{"Image": "nginx:1", "Labels": map[string]any{"com.docker.compose.project": "owned", "com.docker.compose.service": "b"}, "Healthcheck": map[string]any{"Test": []any{"CMD", "private-command"}}}
				switch mode {
				case "healthcheck":
					state["Healthcheck"] = state["Health"]
					delete(state, "Health")
				case "no-health":
					delete(state, "Health")
					config["Healthcheck"] = map[string]any{"Test": []any{"NONE"}}
				case "missing-state":
					state = map[string]any{}
				case "wrong-project":
					config["Labels"] = map[string]any{"com.docker.compose.project": "peer", "com.docker.compose.service": "b"}
				}
				b, _ := json.Marshal([]any{map[string]any{"Id": id, "Image": "sha256:" + strings.Repeat("b", 64), "Config": config, "RestartCount": 2, "State": state}})
				return string(b), nil
			}
			v, e := captureNativeBaseline("docker", "owned", render, names, read)
			if mode == "wrong-project" || mode == "duplicates" || mode == "invalid-scale" {
				if e == nil {
					t.Fatal("accepted invalid scope or count")
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			b, _ := json.Marshal(v)
			if strings.Contains(string(b), "private-") {
				t.Fatal("private native output persisted")
			}
			if mode == "missing-state" && !strings.Contains(string(b), `"state":{}`) {
				t.Fatal("invented state")
			}
		})
	}
}

func TestReleasedSSHBaseline(t *testing.T) {
	f := os.Getenv("RT_SSH_BASELINE")
	if f == "" {
		t.Skip("1.1.19 oracle")
	}
	raw, e := os.ReadFile(f)
	if e != nil {
		t.Fatal(e)
	}
	var cases []struct {
		Mode     string
		Rendered map[string]any
		Names    []string
		Rows     map[string]map[string]any
		Want     map[string]any
	}
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	if e = d.Decode(&cases); e != nil {
		t.Fatal(e)
	}
	for _, v := range cases {
		t.Run(v.Mode, func(t *testing.T) {
			read := func(args []string) (string, error) {
				if args[1] == "ps" {
					ids := []string{}
					for id := range v.Rows {
						ids = append(ids, id)
					}
					return strings.Join(ids, "\n"), nil
				}
				b, _ := json.Marshal([]any{v.Rows[args[len(args)-1]]})
				return string(b), nil
			}
			got, e := captureNativeBaseline("docker", "owned", v.Rendered, v.Names, read)
			a, _ := json.Marshal(got)
			b, _ := json.Marshal(v.Want)
			if e != nil || string(a) != string(b) {
				t.Fatalf("released baseline mismatch: %v\ngot %s\nwant %s", e, a, b)
			}
		})
	}
}
