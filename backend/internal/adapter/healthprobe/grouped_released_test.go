package healthprobe

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/readiness"
	"os"
	"reflect"
	"testing"
)

func TestReleasedGroupedApplication(t *testing.T) {
	path := os.Getenv("RT_DERIVED_CASES")
	if path == "" {
		t.Skip("requires released probe results")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var all struct {
		Samples []struct {
			Mode, Kind, State     string
			Profile, Native, Want readiness.Object
		}
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&all); err != nil || len(all.Samples) != 14 {
		t.Fatal(err, len(all.Samples))
	}
	for _, c := range all.Samples {
		t.Run(c.Kind+"/"+c.Mode+"/"+c.Profile["strategy"].(string)+"/"+c.State, func(t *testing.T) {
			probe := WithApplication(func(context.Context, readiness.Object, readiness.Object) (readiness.Object, error) {
				return c.Native, nil
			}, nil, nil)
			got, err := probe(t.Context(), readiness.Object{"deployment_environment_type": c.Kind, "target_ref": readiness.Object{"mode": c.Mode}, "health_check": c.Profile}, nil)
			if c.Profile["strategy"] == "auto" && c.Native["outcome"] == "healthy" {
				if err != nil || got["outcome"] != "unsupported" {
					t.Errorf("retired profile accepted: %v, %v", got, err)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, c.Want) {
				t.Errorf("got %v, %v; want %v", got, err, c.Want)
			}
		})
	}
}
