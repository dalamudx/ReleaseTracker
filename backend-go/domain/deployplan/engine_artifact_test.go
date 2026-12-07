package deployplan

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestReleasedEngineArtifact(t *testing.T) {
	f := os.Getenv("RT_ENGINE_ARTIFACT")
	if f == "" {
		t.Skip("requires released native artifact oracle")
	}
	var rows []struct {
		Name, Current, Target, Service string
		TargetID                       string `json:"target_id"`
		Selected, Channel, Want        Object
		Running                        []string
		Records                        map[string]SSHImageRecord
	}
	b, err := os.ReadFile(f)
	if err != nil || json.Unmarshal(b, &rows) != nil || len(rows) != 14 {
		t.Fatal("incomplete release oracle", err)
	}
	for _, v := range rows {
		t.Run(v.Name, func(t *testing.T) {
			got, err := EngineArtifactProof(v.Selected, v.Channel, v.Service, v.Current, v.Target, v.Running, v.Records, v.TargetID)
			if err != nil || !reflect.DeepEqual(got, v.Want) {
				t.Fatal("native artifact proof differs", got, v.Want, err)
			}
		})
	}
}
