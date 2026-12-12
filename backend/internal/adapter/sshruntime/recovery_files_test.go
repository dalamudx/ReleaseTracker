package sshruntime

import (
	"encoding/json"
	"os"
	"path"
	"strings"
	"testing"
)

func TestReleasedRecoveryFiles(t *testing.T) {
	f := os.Getenv("RT_SSH_RECOVERY")
	if f == "" {
		t.Skip("requires ssh-recovery release oracle")
	}
	var cases []struct {
		Label, Action string
		Saved, Live   map[string]*string
		Changes       []savedFileChange
		Token         *string
		Strategy      string
		LockPresent   bool `json:"lock_present"`
		Runtime       bool `json:"runtime_checked"`
		Replaced      bool
		Reason        *string
	}
	b, e := os.ReadFile(f)
	if e != nil || json.Unmarshal(b, &cases) != nil || len(cases) != 22 {
		t.Fatal("invalid release cases")
	}
	p := ComposeProject{Project: "rt", Dir: "/owned", Tool: "docker_compose", Config: []string{"compose.yml"}, Strategy: "source"}
	for _, v := range cases {
		t.Run(v.Action+"/"+v.Label, func(t *testing.T) {
			s := recoveryFiles{Inputs: v.Saved, Changes: v.Changes, Token: strings.Repeat("a", 32), LockPath: path.Join(p.Dir, ".releasetracker-"+fileHash(p.Dir + "\x00rt")[:20]+".lock")}
			p := p
			p.Strategy = v.Strategy
			d, e := p.reviewRecoveryFiles(p.Dir, v.Action, s, SourceInputs{v.Live}, v.Token, v.LockPresent)
			if (e == nil) != (v.Reason == nil || v.Runtime) || d.checkRuntime != v.Runtime || (d.change != nil) != v.Replaced {
				t.Fatal("file or lock decision differs", e)
			}
			if d.change != nil && (d.change.Before != v.Changes[0].Before || d.change.Path != v.Changes[0].Path) {
				t.Fatal("restore bytes differ")
			}
			s.LockPath = "/wrong"
			if _, e = p.reviewRecoveryFiles(p.Dir, v.Action, s, SourceInputs{v.Live}, v.Token, v.LockPresent); e == nil {
				t.Fatal("unrelated lock accepted")
			}
		})
	}
}
