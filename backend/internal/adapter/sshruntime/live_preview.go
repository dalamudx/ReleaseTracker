package sshruntime

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/pkg/sftp"
	"gopkg.in/yaml.v3"
	"io"
	"strings"
)

// PublicSourceReview deliberately omits staged files, process environment, and the raw Compose render.
type PublicSourceReview = deployenv.SSHSourceReview

func readComposeRender(c *Connection, cwd string, args []string) (map[string]any, error) {
	args = append(args, "config")
	for i, a := range args {
		args[i] = quoteArg(a)
	}
	out, e := c.readCommand(cwd + strings.Join(args, " "))
	if e != nil {
		return nil, e
	}
	var obj map[string]any
	dec := yaml.NewDecoder(strings.NewReader(out))
	if e = dec.Decode(&obj); e != nil || obj == nil || !errors.Is(dec.Decode(new(any)), io.EOF) {
		return nil, errImagePlan
	}
	raw, e := json.Marshal(obj)
	if e != nil {
		return nil, errImagePlan
	}
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	var rendered map[string]any
	if e = d.Decode(&rendered); e != nil {
		return nil, errImagePlan
	}
	return rendered, nil
}
func quoteArg(v string) string { return "'" + strings.ReplaceAll(v, "'", `'"'"'`) + "'" }
func PreviewOwnedSource(ctx context.Context, target deployenv.Material, jump *deployenv.Material, ref map[string]any, want deployenv.SSHProjectOwner, key []byte, bindings deployplan.BoundServices) (PublicSourceReview, error) {
	return reviewOwnedInputs(ctx, target, jump, ref, want, key, bindings, nil, nil)
}

// AdmissionReason reports only stable codes, never command output or file contents.
func AdmissionReason(err error) (code string, permanent bool) {
	switch {
	case errors.Is(err, ErrPinRequired), errors.Is(err, ErrPinMismatch):
		return "ssh_host_key_unverified", true
	case errors.Is(err, ErrConfig), errors.Is(err, ErrProxy):
		return "invalid_ssh_configuration", true
	case errors.Is(err, errDiscovery):
		return "ssh_discovery_unverified", false
	case errors.Is(err, errProject):
		return "ssh_compose_project_unverified", false
	case errors.Is(err, errImagePlan):
		return errImagePlan.Error(), true
	case errors.Is(err, ErrAuth):
		return ErrAuth.Error(), false
	case errors.Is(err, errIdentity):
		return "ssh_inspection_failed", false
	}
	return "", false
}

// Admission collects private running-image evidence over the same pinned session as the file review. Do not expose it as the public preview response.
func ReadOwnedAdmission(ctx context.Context, target deployenv.Material, jump *deployenv.Material, ref map[string]any, want deployenv.SSHProjectOwner, key []byte, bindings deployplan.BoundServices) (deployplan.Evidence, error) {
	var ev deployplan.Evidence
	_, e := reviewOwnedInputs(ctx, target, jump, ref, want, key, bindings, &ev, nil)
	if e != nil {
		return deployplan.Evidence{}, e
	}
	return ev, nil
}
func reviewOwnedInputs(ctx context.Context, target deployenv.Material, jump *deployenv.Material, ref map[string]any, want deployenv.SSHProjectOwner, key []byte, bindings deployplan.BoundServices, admission *deployplan.Evidence, visit func(*Connection, *sftp.Client, preparedSource) error) (PublicSourceReview, error) {
	var review PublicSourceReview
	_, e := inspectProject(ctx, target, jump, ref, func(p ComposeProject, owner deployenv.SSHProjectOwner, fs *sftp.Client, c *Connection) error {
		s := preparedSource{project: p, owner: owner}
		e := s.read(ctx, target, ref, want, key, bindings, admission, fs, c)
		review = s.review
		if e == nil && visit != nil {
			e = visit(c, fs, s)
		}
		return e
	})
	if e != nil {
		return PublicSourceReview{}, e
	}
	return review, nil
}
