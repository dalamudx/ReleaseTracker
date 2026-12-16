package executormgmt

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestSnapshotRedaction(t *testing.T) {
	for _, runtime := range []string{"docker", "podman", "portainer", "kubernetes", "ssh"} {
		t.Run(runtime, func(t *testing.T) {
			raw := `{"password":"private-one","nested":[{"API_TOKEN":"private-two","environment":["DB_PASSWORD=private-three","PUBLIC=ok"]}],"count":9007199254740993,"normal":"visible"}`
			var data map[string]any
			dec := json.NewDecoder(strings.NewReader(raw))
			dec.UseNumber()
			if e := dec.Decode(&data); e != nil {
				t.Fatal(e)
			}
			before, _ := json.Marshal(data)
			view := RedactSnapshot(data, runtime)
			after, _ := json.Marshal(data)
			public, _ := json.Marshal(view)
			if string(before) != string(after) || strings.Contains(string(public), "private-") || view["normal"] != "visible" || !reflect.DeepEqual(view["count"], data["count"]) {
				t.Fatal(string(public))
			}
		})
	}
	for _, c := range []struct{ runtime, raw string }{
		{"portainer", `{"deployment_environment":{"url":"private-one"},"env":[{"name":"DB_PASSWORD","value":"private-two"}]}`},
		{"kubernetes", `{"runtime_connection":{"url":"private-legacy"}}`},
		{"portainer", `{"replica_restore_secret":{"Config":{"Cmd":["private-cmd"],"Env":["ORDINARY=private-env"]}}}`},
		{"kubernetes", `{"mode":"helm_release","release":"private-one","helm_configuration":{"anything":"private-two"},"resources":[{"kind":"Secret","data":{"arbitrary":"private-three"}}],"values":{"entry":{"secret":true,"arbitrary":"private-four"}}}`},
		{"ssh", `{"kind":"ssh_compose_encrypted_v1","secret":"private-one"}`},
	} {
		var data map[string]any
		if e := json.Unmarshal([]byte(c.raw), &data); e != nil {
			t.Fatal(e)
		}
		view, _ := json.Marshal(RedactSnapshot(data, c.runtime))
		if strings.Contains(string(view), "private-") {
			t.Fatal(string(view))
		}
	}
}
