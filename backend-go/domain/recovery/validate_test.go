package recovery

import "testing"

func TestValidateKubeSnapshot(t *testing.T) {
	ref := Object{"namespace": "fixture", "kind": "Deployment", "name": "web"}
	for _, label := range []string{"valid", "empty", "mode", "coordinate", "workload", "containers", "service", "image"} {
		t.Run(label, func(t *testing.T) {
			s := Object{"mode": "kubernetes_workload", "namespace": "fixture", "kind": "Deployment", "name": "web", "workload": Object{"metadata": Object{"uid": "one"}}, "containers": Object{"web": "nginx:1"}}
			switch label {
			case "empty":
				s = nil
			case "mode":
				s["mode"] = "helm_release"
			case "coordinate":
				s["namespace"] = "different"
			case "workload":
				s["workload"] = Object{}
			case "containers":
				s["containers"] = []any{}
			case "service":
				s["containers"] = Object{" ": "nginx:1"}
			case "image":
				s["containers"] = Object{"web": " "}
			}
			if message := ValidateKubeSnapshot(ref, s); (message == "") != (label == "valid") {
				t.Fatal(label, message)
			}
		})
	}
}
