package executormgmt

import "errors"

var (
	ErrConflict     = errors.New("conflict")
	ErrInvalidInput = errors.New("invalid_input")
)

type RepositoryWebhookInput struct {
	TrackerSourceID int64          `json:"tracker_source_id"`
	Provider        string         `json:"provider"`
	Enabled         bool           `json:"enabled"`
	AuthMode        string         `json:"auth_mode"`
	Secret          *string        `json:"secret"`
	Config          map[string]any `json:"config"`
}

type RuntimeConnectionInput struct {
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
	Name                string                `json:"name"`
	RuntimeType         string                `json:"runtime_type"`
	RuntimeConnectionID int64                 `json:"runtime_connection_id"`
	TrackerName         string                `json:"tracker_name"`
	TrackerSourceID     *int64                `json:"tracker_source_id"`
	ChannelName         *string               `json:"channel_name"`
	ServiceBindings     []ServiceBindingInput `json:"service_bindings"`
	Enabled             *bool                 `json:"enabled"`
	UpdateMode          string                `json:"update_mode"`
	AutoUpdatePolicy    string                `json:"auto_update_policy"`
	ImageSelectionMode  string                `json:"image_selection_mode"`
	ImageReferenceMode  string                `json:"image_reference_mode"`
	TargetRef           map[string]any        `json:"target_ref"`
	MaintenanceWindow   map[string]any        `json:"maintenance_window"`
	HealthCheck         map[string]any        `json:"health_check"`
	Description         *string               `json:"description"`
}
