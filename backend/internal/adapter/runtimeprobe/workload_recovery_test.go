package runtimeprobe

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestReleasedRecoveryWorkload(t *testing.T) {
	f := os.Getenv("RT_RECOVERY_WORKLOAD")
	if f == "" {
		t.Skip("requires recovery-workload oracle")
	}
	file, e := os.Open(f)
	if e != nil {
		t.Fatal(e)
	}
	defer file.Close()
	var cases []struct {
		Label          string
		Ref            WorkloadRef
		Snapshot, Live recoveryObject
		Body           any
	}
	d := json.NewDecoder(file)
	d.UseNumber()
	if d.Decode(&cases) != nil || len(cases) != 25 {
		t.Fatal("incomplete recovery oracle", len(cases))
	}
	for _, c := range cases {
		t.Run(c.Label, func(t *testing.T) {
			before, _ := json.Marshal(c.Snapshot)
			r, e := reviewWorkloadRecovery(c.Ref, c.Live, c.Snapshot)
			after, _ := json.Marshal(c.Snapshot)
			if string(before) != string(after) {
				t.Fatal("private projection mutated snapshot")
			}
			if (e == nil) != (c.Body != nil) {
				t.Fatal("decision differs", e)
			}
			if e != nil {
				if r.body != "" {
					t.Fatal("partial recovery body")
				}
				return
			}
			var got any
			d := json.NewDecoder(strings.NewReader(r.body))
			d.UseNumber()
			if d.Decode(&got) != nil || !reflect.DeepEqual(got, c.Body) {
				t.Fatal("review differs from submitted released patch")
			}
			if strings.Contains(fmt.Sprintf("%v %#v", r, r), "fixture-only") {
				t.Fatal("review not private")
			}
		})
	}
}
