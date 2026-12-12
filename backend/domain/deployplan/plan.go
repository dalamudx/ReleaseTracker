package deployplan

// Plan is the persisted review; approval alone never authorizes a runtime write.
type Plan struct {
	ID           int64    `json:"id"`
	TaskID       int64    `json:"task_id"`
	ExecutorID   int64    `json:"executor_id"`
	TargetID     string   `json:"target_id"`
	Fingerprint  string   `json:"fingerprint"`
	IdentityKey  string   `json:"identity_key"`
	EvidenceHash string   `json:"evidence_hash"`
	Summary      Object   `json:"summary"`
	State        string   `json:"state"`
	Reason       string   `json:"reason"`
	CreatedAt    float64  `json:"created_at"`
	ExpiresAt    float64  `json:"expires_at"`
	ApprovedAt   *float64 `json:"approved_at"`
	ApprovedBy   *string  `json:"approved_by"`
	AppliedAt    *float64 `json:"applied_at"`
}
