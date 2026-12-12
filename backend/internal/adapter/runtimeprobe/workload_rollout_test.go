package runtimeprobe

import (
	"encoding/json"
	"os"
	"testing"
)

func TestReleasedRolloutConditions(t *testing.T) {
	path := os.Getenv("RT_ROLLOUT_ORACLE")
	if path == "" {
		t.Skip("requires workload-rollout oracle")
	}
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	var cases []struct {
		Name, State string
		Object      workloadDocument
	}
	if json.Unmarshal(b, &cases) != nil || len(cases) != 21 {
		t.Fatal("incomplete controller oracle", len(cases))
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			_, got, _ := c.Object.rollout(c.Object.Metadata.Generation)
			if got != c.State {
				t.Fatalf("got %s want %s", got, c.State)
			}
		})
	}
}
