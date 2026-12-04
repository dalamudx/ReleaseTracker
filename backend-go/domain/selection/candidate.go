package selection

import (
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
)

// Candidate is an observation in the current ledger, not an audit or deploy decision.
type Candidate struct {
	discovery.Release
	Tracker          string     `json:"tracker_name"`
	Kind             string     `json:"tracker_type"`
	Digest           *string    `json:"artifact_digest"`
	Confirmed        *bool      `json:"candidate_confirmed"`
	Aliases          []string   `json:"aliases"`
	Logical          *string    `json:"logical_version"`
	Channel          *string    `json:"channel_name,omitempty"`
	OCIVersion       *string    `json:"oci_version,omitempty"`
	OCIRevision      *string    `json:"oci_revision,omitempty"`
	OCISource        *string    `json:"oci_source,omitempty"`
	ArtifactCreated  *time.Time `json:"artifact_created_at"`
	RegistryPushed   *time.Time `json:"registry_pushed_at"`
	RegistryCreated  *time.Time `json:"registry_created_at"`
	RegistryModified *time.Time `json:"registry_modified_at"`
	FirstObserved    *string    `json:"first_observed_at,omitempty"`
	Created          string     `json:"created_at"`
}

func (c Candidate) Identity() string {
	if c.Digest != nil && *c.Digest != "" {
		return *c.Digest
	}
	if c.Commit != nil {
		return *c.Commit
	}
	return ""
}
