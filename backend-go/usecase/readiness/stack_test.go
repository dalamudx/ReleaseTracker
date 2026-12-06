package readiness

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestReleasedStackProbe(t *testing.T) {
	path := os.Getenv("RT_STACK_PROBE")
	if path == "" {
		t.Skip("requires released Portainer observer fixture")
	}
	f, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.UseNumber()
	var cases []struct {
		Mode                                                    string
		Current, Verification, Expected, Immutable, Owner, Want Object
	}
	if e = dec.Decode(&cases); e != nil || len(cases) != 15 {
		t.Fatal("invalid fixture", e)
	}
	for _, c := range cases {
		t.Run(c.Mode, func(t *testing.T) {
			got := StackNativeResult(c.Current, c.Verification, c.Expected, c.Immutable, c.Owner)
			if !reflect.DeepEqual(got, c.Want) {
				t.Fatalf("got %v; want %v", got, c.Want)
			}
		})
	}
}
