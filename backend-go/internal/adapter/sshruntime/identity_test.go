package sshruntime

import (
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
)

func TestReleasedSSHIdentity(t *testing.T) {
	p := os.Getenv("RT_SSH_IDENTITY")
	if p == "" {
		t.Skip("requires ssh-identity oracle")
	}
	raw, e := os.ReadFile(p)
	var cases []struct {
		Engine, Info, Machine, Want string
		Calls                       []string
	}
	if e != nil || json.Unmarshal(raw, &cases) != nil || len(cases) < 10 {
		t.Fatal("missing cases")
	}
	for i, v := range cases {
		calls := 0
		key, e := runtimeIdentity(v.Engine, func(cmd string) (string, error) {
			if calls >= len(v.Calls) || cmd != v.Calls[calls] {
				t.Fatal(i, "unexpected read", cmd)
			}
			calls++
			if calls == 1 {
				return v.Info, nil
			}
			return v.Machine, nil
		})
		if key != v.Want || (e == nil) != (v.Want != "") || calls != len(v.Calls) {
			t.Fatal(i, "identity differs", e, calls)
		}
	}
}
func TestIdentityReadBoundary(t *testing.T) {
	if _, e := runtimeIdentity("docker; whoami", func(string) (string, error) { t.Fatal("unexpected read"); return "", nil }); e == nil {
		t.Fatal("invalid engine")
	}
	var out boundedIdentity
	out.Write([]byte(strings.Repeat("x", 1<<20)))
	out.Write([]byte("x"))
	if !out.over || out.buf.Len() != 1<<20 {
		t.Fatal("unbounded output")
	}
	if _, bypass := any(&out).(io.ReaderFrom); bypass {
		t.Fatal("ReaderFrom would bypass the output limit")
	}
}
