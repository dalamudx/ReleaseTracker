package executormgmt

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dalamudx/ReleaseTracker/backend/domain/webhook"
)

var (
	ErrConflict     = errors.New("conflict")
	ErrInvalidInput = errors.New("invalid_input")
)

type RepositoryWebhookInput struct {
	TrackerSourceID int64   `json:"tracker_source_id"`
	Provider        string  `json:"provider"`
	Enabled         bool    `json:"enabled"`
	AuthMode        string  `json:"auth_mode"`
	Secret          *string `json:"secret"`
	webhook.Config
}

func (in *RepositoryWebhookInput) Validate() error {
	if in.TrackerSourceID <= 0 {
		return fmt.Errorf("%w: tracker_source_id is required", ErrInvalidInput)
	}
	switch in.Provider {
	case "github", "gitea", "forgejo":
		if in.AuthMode != "hmac" {
			return fmt.Errorf("%w: HMAC authentication is required", ErrInvalidInput)
		}
	case "gitlab":
		if in.AuthMode != "gitlab_signing" && in.AuthMode != "gitlab_token" {
			return fmt.Errorf("%w: Invalid GitLab authentication mode", ErrInvalidInput)
		}
	default:
		return fmt.Errorf("%w: Unsupported webhook provider", ErrInvalidInput)
	}
	if in.Secret != nil {
		if n := utf8.RuneCountInString(*in.Secret); n < 16 || n > 512 || strings.TrimSpace(*in.Secret) == "" {
			return fmt.Errorf("%w: Secret must be 16 to 512 characters", ErrInvalidInput)
		}
		if in.AuthMode == "gitlab_signing" {
			if _, ok := webhook.GitLabSigningKey(*in.Secret); !ok {
				return fmt.Errorf("%w: Invalid GitLab signing token", ErrInvalidInput)
			}
		}
	}
	if !in.Release && !in.Workflow {
		return fmt.Errorf("%w: Enable at least one webhook event", ErrInvalidInput)
	}
	if len(in.Linked) > 20 || len(in.Branches) > 20 || len(in.Workflows) > 20 {
		return fmt.Errorf("%w: At most 20 entries per webhook list", ErrInvalidInput)
	}
	for i, id := range in.Linked {
		if id <= 0 || id == in.TrackerSourceID || slices.Contains(in.Linked[:i], id) {
			return fmt.Errorf("%w: Invalid or duplicate linked source", ErrInvalidInput)
		}
	}
	for _, filters := range []*[]string{&in.Branches, &in.Workflows} {
		clean := make([]string, 0, len(*filters))
		for _, pattern := range *filters {
			pattern = strings.TrimSpace(pattern)
			if pattern == "" || utf8.RuneCountInString(pattern) > 200 {
				return fmt.Errorf("%w: Filters must be non-empty and at most 200 characters", ErrInvalidInput)
			}
			if !slices.Contains(clean, pattern) {
				clean = append(clean, pattern)
			}
		}
		*filters = clean
	}
	return nil
}

type DeploymentEnvironmentInput struct {
	Name         string         `json:"name"`
	Type         string         `json:"type"`
	Enabled      *bool          `json:"enabled"`
	Config       map[string]any `json:"config"`
	CredentialID *int64         `json:"credential_id"`
	Description  *string        `json:"description"`
}

type ServiceBindingInput struct {
	Service         string `json:"service"`
	TrackerSourceID int64  `json:"tracker_source_id"`
	ChannelName     string `json:"channel_name"`
}

type ExecutorInput struct {
	Name                      string                `json:"name"`
	DeploymentEnvironmentType string                `json:"deployment_environment_type"`
	DeploymentEnvironmentID   int64                 `json:"deployment_environment_id"`
	TrackerName               string                `json:"tracker_name"`
	TrackerSourceID           *int64                `json:"tracker_source_id"`
	ChannelName               *string               `json:"channel_name"`
	ServiceBindings           []ServiceBindingInput `json:"service_bindings"`
	Enabled                   *bool                 `json:"enabled"`
	UpdateMode                string                `json:"update_mode"`
	AutoUpdatePolicy          string                `json:"auto_update_policy"`
	ImageSelectionMode        string                `json:"image_selection_mode"`
	ImageReferenceMode        string                `json:"image_reference_mode"`
	TargetRef                 map[string]any        `json:"target_ref"`
	MaintenanceWindow         map[string]any        `json:"maintenance_window"`
	HealthCheck               map[string]any        `json:"health_check"`
	Description               *string               `json:"description"`
}
