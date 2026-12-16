// Package deployenv describes private runtime-adapter inputs, not HTTP responses or authorization to deploy.
package deployenv

import (
	"crypto/sha256"
	"errors"
	"log/slog"
	"regexp"

	"github.com/dalamudx/ReleaseTracker/backend/domain/legacyjson"
)

var ErrDisabled = errors.New("deployment_environment_disabled")
var ErrMissingCredential = errors.New("credential_not_found")
var ErrCredentialType = errors.New("credential_type_mismatch")
var ErrMaterial = errors.New("invalid_runtime_material")

var apiVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+(?:\.[0-9]+)?$`)

func ValidEngineAPIVersion(version string) bool { return apiVersion.MatchString(version) }

type Material struct {
	ID           int64          `json:"id"`
	Kind         string         `json:"type"`
	Config       map[string]any `json:"-"`
	Secrets      map[string]any `json:"-"`
	CredentialID *int64         `json:"-"`
	SSHJump      *Material      `json:"-"`
}

func (m Material) String() string   { return "deployment environment (private material omitted)" }
func (m Material) GoString() string { return m.String() }
func (m Material) LogValue() slog.Value {
	return slog.GroupValue(slog.Int64("id", m.ID), slog.String("type", m.Kind))
}
func (m Material) Fingerprint() ([32]byte, error) {
	var id any
	if m.CredentialID != nil {
		id = *m.CredentialID
	}
	s, e := legacyjson.Sorted(map[string]any{"type": m.Kind, "config": m.Config, "secrets": m.Secrets, "credential_id": id}, true)
	if e != nil {
		return [32]byte{}, ErrMaterial
	}
	return sha256.Sum256([]byte(s)), nil
}
