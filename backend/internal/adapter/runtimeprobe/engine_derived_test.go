package runtimeprobe

import (
	"encoding/json"
	"os"
	"testing"
)

func TestReleasedDerivedEndpoint(t *testing.T) {
	p := os.Getenv("RT_DERIVED_CASES")
	if p == "" {
		t.Skip("requires released resolver fixtures")
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Host       string
		Port, Configured int
		Network          json.RawMessage
	}
	var all struct{ Endpoints json.RawMessage }
	if err := json.Unmarshal(b, &all); err != nil {
		t.Fatal(err)
	}
	b = all.Endpoints
	if err = json.Unmarshal(b, &cases); err != nil || len(cases) != 14 {
		t.Fatal(err, len(cases))
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			h, p := derivedEndpoint(c.Network, "127.0.0.1", c.Configured)
			if h != c.Host || p != c.Port {
				t.Fatalf("got %s:%d want %s:%d", h, p, c.Host, c.Port)
			}
		})
	}
}
