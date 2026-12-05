package runtimeprobe

import (
	"context"
	"strings"
	"testing"
)

func TestPartialStackPullGuard(t *testing.T) {
	for _, alias := range []string{"nginx:1", "nginx:latest", "nginx", "nginx@sha256:bad"} {
		s, e := stackImages("services: {selected: {image: 'alpine:1'}, held: {image: '"+alias+"'}}", map[string]string{"selected": "alpine:2"})
		if e != nil {
			t.Fatal(e)
		}
		s.client = &Portainer{}
		if e = s.SubmitImages(t.Context(), StackEvidence{}, func(context.Context) error { t.Fatal("reached write boundary"); return nil }); e != ErrUnselectedStackPull {
			t.Fatal(alias, e)
		}
	}
	s, e := stackImages("services: {selected: {image: 'alpine:1'}, held: {image: 'nginx@sha256:"+strings.Repeat("1", 64)+"'}}", nil)
	if e != nil {
		t.Fatal(e)
	}
	s.client = &Portainer{}
	if e = s.SubmitImages(t.Context(), StackEvidence{}, func(context.Context) error { t.Fatal("no-op wrote"); return nil }); e != nil {
		t.Fatal(e)
	}
}
