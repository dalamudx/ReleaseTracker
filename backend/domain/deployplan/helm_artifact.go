package deployplan

// HelmArtifact records the checksummed archive applied by an admitted deployment and the identity of its native revision. Version/revision without RecordUID is historical, not proof of today's install.
type HelmArtifact struct {
	RecordUID       string
	Version, Digest string
	Revision        int
}
