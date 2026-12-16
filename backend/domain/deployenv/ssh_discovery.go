package deployenv

import (
	"context"
	"errors"
)

type ProjectDiscovery struct {
	Items      []ProjectItem     `json:"items"`
	Tools      []ToolProbe       `json:"tools"`
	Warnings   []string          `json:"warnings"`
	Truncated  bool              `json:"truncated"`
	ReadOnly   bool              `json:"read_only"`
	EngineKeys map[string]string `json:"-"`
}

type ProjectOwner struct {
	ID   int64  `json:"executor_id"`
	Name string `json:"name"`
}
type ProjectItem struct {
	ID       string        `json:"id"`
	Engine   string        `json:"engine"`
	Project  string        `json:"project"`
	Dir      string        `json:"working_dir"`
	Config   []string      `json:"config_files"`
	Env      []string      `json:"env_files"`
	Profiles []string      `json:"profiles"`
	Tool     *string       `json:"tool"`
	Choices  []string      `json:"tool_choices"`
	Strategy string        `json:"write_strategy"`
	Services []string      `json:"services"`
	Warnings []string      `json:"warnings"`
	Owner    *ProjectOwner `json:"owner"`
	Verified bool          `json:"ownership_verified"`
}

type ToolProbe struct {
	Name      string  `json:"tool"`
	Available bool    `json:"available"`
	Engine    string  `json:"engine"`
	Reason    *string `json:"reason"`
	Alias     string  `json:"alias_of,omitempty"`
}

var ErrDiscoverRequest = errors.New("A saved deployment environment ID is required")
var ErrSSHRequired = errors.New("An enabled SSH connection is required")
var ErrDiscoverFailed = errors.New("SSH Compose discovery failed")

type SSHDiscoveryRead func(context.Context, Material, *Material) (ProjectDiscovery, error)
