package deployplan

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestReleasedStackMember(t *testing.T) {
	p := os.Getenv("RT_STACK_MEMBER")
	if p == "" {
		t.Skip("requires portainer-member oracle")
	}
	f, e := os.Open(p)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.UseNumber()
	var rows []struct {
		Label                                string
		Spec, Inspect, Image, Live, Override Object
	}
	if e = d.Decode(&rows); e != nil || len(rows) != 9 {
		t.Fatal("invalid oracle", e)
	}
	for _, r := range rows {
		t.Run(r.Label, func(t *testing.T) {
			live, override, e := StackMemberConfiguration("web", r.Spec, r.Inspect, r.Image)
			if (e != nil) != (r.Live == nil) || !reflect.DeepEqual(live, r.Live) || !reflect.DeepEqual(override, r.Override) {
				t.Fatal("native configuration differs from release", e)
			}
		})
	}
}
