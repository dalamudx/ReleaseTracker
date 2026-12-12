package policy

// ReleaseHistoryCleanupResult mirrors Python ReleaseHistoryCleanupResponse.
type ReleaseHistoryCleanupResult struct {
	Action                              string `json:"action"`
	RetentionCount                      int    `json:"retention_count"`
	TrackersScanned                     int    `json:"trackers_scanned"`
	TrackerReleaseHistoryDeleted        int    `json:"tracker_release_history_deleted"`
	TrackerReleaseHistorySourcesDeleted int    `json:"tracker_release_history_sources_deleted"`
	SourceReleaseHistoryDeleted         int    `json:"source_release_history_deleted"`
	SourceReleaseRunObservationsDeleted int    `json:"source_release_run_observations_deleted"`
	SQLiteOptimizePerformed             bool   `json:"sqlite_optimize_performed"`
	WALCheckpointPerformed              bool   `json:"wal_checkpoint_performed"`
	VacuumPerformed                     bool   `json:"vacuum_performed"`
}

// SnapshotHistoryCleanupResult mirrors Python SnapshotHistoryCleanupResponse.
type SnapshotHistoryCleanupResult struct {
	Action           string `json:"action"`
	RetentionCount   int    `json:"retention_count"`
	ExecutorsScanned int    `json:"executors_scanned"`
	ExecutorsPruned  int    `json:"executors_pruned"`
	SnapshotsDeleted int    `json:"snapshots_deleted"`
}
