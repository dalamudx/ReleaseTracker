package runtimeprobe

import (
	"strings"
	"testing"
)

func TestRecoveryInit(t *testing.T) {
	image := "nginx@sha256:" + strings.Repeat("f", 64)
	saved := map[string]string{"init": image}
	s := []recoveryInitSpec{{Name: "init", Image: image}}
	r := []recoveryInitStatus{{Name: "init", ImageID: image}}
	zero := 0
	r[0].State.Terminated = &struct{ ExitCode *int }{&zero}
	if checkRecoveryInit(saved, s, r) != "" {
		t.Fatal("completed pinned init rejected")
	}
	r[0].ImageID = "nginx@sha256:" + strings.Repeat("a", 64)
	if checkRecoveryInit(saved, s, r) == "" {
		t.Fatal("wrong init digest accepted")
	}
	r[0].ImageID = image
	s[0].RestartPolicy = "Always"
	if checkRecoveryInit(saved, s, r) == "" {
		t.Fatal("terminated sidecar accepted")
	}
	r[0].Ready = true
	r[0].State.Running = &struct{}{}
	if checkRecoveryInit(saved, s, r) != "" {
		t.Fatal("running sidecar rejected")
	}
}
