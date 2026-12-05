package sshruntime

import (
	"context"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/pkg/sftp"
	"maps"
	"slices"
	"strings"
)

// Private prepared inputs belong to the same pinned SSH session as the review. Never serialize this structure as an API response.
type preparedSource struct {
	project          ComposeProject
	owner            runtimeconn.SSHProjectOwner
	inputs           SourceInputs
	plan             LiteralImagePlan
	rendered         map[string]any
	current, targets map[string]string
	review           PublicSourceReview
}

func (preparedSource) String() string     { return "private prepared SSH project" }
func (p preparedSource) GoString() string { return p.String() }

func CaptureOwnedBaseline(ctx context.Context, target runtimeconn.Material, jump *runtimeconn.Material, ref map[string]any, want runtimeconn.SSHProjectOwner, key []byte, bindings deployplan.BoundServices) (map[string]any, error) {
	var baseline map[string]any
	_, e := reviewOwnedInputs(ctx, target, jump, ref, want, key, bindings, nil, func(c *Connection, _ *sftp.Client, p preparedSource) error {
		engine := "docker"
		if strings.HasPrefix(p.project.Tool, "podman") {
			engine = "podman"
		}
		read := func(args []string) (string, error) {
			for i, v := range args {
				args[i] = quoteArg(v)
			}
			return c.readCommand("cd " + quoteArg(p.owner.Directory) + " && " + strings.Join(args, " "))
		}
		var err error
		baseline, err = captureNativeBaseline(engine, p.project.Project, p.rendered, slices.Sorted(maps.Keys(bindings)), read)
		return err
	})
	if e != nil {
		return nil, e
	}
	return baseline, nil
}
