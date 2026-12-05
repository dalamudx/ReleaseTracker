package sshruntime

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"golang.org/x/crypto/ssh"
	"testing"
	"time"
)

func TestSSHWritePolicy(t *testing.T) {
	_, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	signer, e := ssh.NewSignerFromKey(key)
	if e != nil {
		t.Fatal(e)
	}
	id := int64(2)
	for _, tc := range []struct {
		name    string
		value   any
		seconds int
	}{{"default", nil, 90}, {"minimum", 1, 1}, {"maximum", 600, 600}, {"zero", 0, 0}, {"excess", 601, 0}, {"bool", true, 0}, {"string", "90", 0}, {"float", 90.0, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			m := runtimeconn.Material{ID: 1, Kind: "ssh", CredentialID: &id, Config: map[string]any{"host": "fixture.invalid", "port": 22, "username": "fixture", "host_key": string(ssh.MarshalAuthorizedKey(signer.PublicKey()))}, Secrets: map[string]any{"auth_method": "password", "password": "fixture"}}
			if tc.value != nil {
				m.Config["operation_policy"] = map[string]any{"write_timeout_seconds": tc.value}
			}
			p, e := prepare(m)
			if tc.seconds == 0 {
				if !errors.Is(e, ErrConfig) {
					t.Fatal(e)
				}
				return
			}
			if e != nil || p.writeTimeout != time.Duration(tc.seconds)*time.Second || p.timeout != 20*time.Second {
				t.Fatal(e, p.writeTimeout, p.timeout)
			}
		})
	}
}
func TestSSHMutationNeverRetries(t *testing.T) {
	c := &Connection{writeTimeout: time.Second}
	calls := 0
	err := errors.New("fixture uncertain completion")
	e := c.writeOperation(t.Context(), func() error { calls++; return err })
	if calls != 1 || !errors.Is(e, err) {
		t.Fatal(calls, e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	e = c.writeOperation(ctx, func() error { calls++; return nil })
	if calls != 1 || !errors.Is(e, context.Canceled) {
		t.Fatal(calls, e)
	}
}
