# Tracker management (1.1.19)

`bash backend-go/compat/run-oracle.sh tracker-management` runs the released admin router in an isolated container and sends requests to the Go router backed by its paired frozen database copy. Both verify the same synthetic admin session issued by the original login service. The Go replay uses the issuing instance's timezone (UTC): 1.1.19 stores some session timestamps without an offset. The temporary token, DB and system key are not retained.

Compare the entire JSON body for sixteen list requests and four detail/config pairs. Fixtures include an actual ready container selection, a disabled source, a disabled tracker, nondefault fetch settings, Unicode, SQL wildcard search, zero/negative limits and an empty page. Search uses source configuration values rather than serialized JSON keys. Also check unauthorized, missing tracker and invalid integer responses. These endpoints read a single snapshot and never issue the 1.1.19 cleanup write. This does not exercise tracker editing or deployment.

The same authenticated replay covers twelve history queries and twelve selection diagnostics: visible history roots, active container aliases, source contributions, artifacts, prerelease filters, incompatible ordering families, named extraction failures, pinned tags and ownership errors. History and diagnostics only read; neither endpoint performs a fetch or changes a binding.

Seven manual-check requests also replay against a private writable copy. The authenticated operation and task receipt share a transaction. This includes a second click after a task starts, a revoked session and missing browser CSRF. `RegisterTrackerWrites` is not mounted on the frozen preview.

Eight released CRUD controls exercise creation, duplicate names, a non-destructive channel edit (retains the source ID), refused rename, configuration readback, an invalid regex, deletion of an unbound tracker and its subsequent 404. The Go write replay checks those outcomes, except that the approved channel-rule policy rejects the invalid edit with 422 instead of saving it. Generated timestamps are validated but not required to match different request times.

## Removing a bound source

`bash backend-go/compat/run-oracle.sh source-removal` uses the released admin endpoints to create container sources A (nginx) and B (haproxy), then an executor bound to A. It freezes the paired database before the first deletion. The released update removes A, leaves the enabled executor with a null binding, and a manual run can enqueue B's digest. Nothing claims the deployment.
The Go replay of the same authenticated edit, and of whole-tracker deletion, instead requires HTTP 409, a readable `detail` and `executors: [{id, name}]`. No partial edit, null binding or new task is allowed. After explicitly rebinding to B, removing A succeeds; deleting the tracker still fails until B is unbound. `TestBoundSourceRemovalScope` also covers disabled Helm executors, cross-tracker Compose services, deduplication, a concurrent binding commit, unrelated trackers and rollback on a late failure. Only the explicitly write-enabled router has these mutations.

Set `RT_REMOVAL_UI=1` to replay with the release image's original web assets in Playwright. The test-only loopback server uses a writable copy, a live session reader, real management routes and a closed registry transport. Only the separately scoped credential picker uses the released masked response. The browser creates a tracker, confirms a bound delete is refused, edits the existing image channel, submits a manual check and displays its history. Both the HTTP history and the executor binding must then select `2.0` with the tested digest. No runtime socket is mounted and no deployment is claimed.


## Executor history

`bash backend-go/compat/run-oracle.sh executor-history` compares 24 authenticated and unauthenticated HTTP responses from the released executor router and the Go preview on a paired frozen database. It checks default and boundary pagination, tied-timestamp ordering, status and version/message search, Unicode and SQL wildcards, duplicate query keys, invalid integers, missing executors, timezone offsets, null/invalid diagnostics and exact integers above the floating-point precision limit. Totals and records come from one read transaction; no runtime adapter, task, snapshot or cleanup write is invoked.

`TestExecutorHistoryPagination` additionally checks Bearer and Cookie reads, administrator identity changes and session revocation against the live test database.

The same released replay covers seven history-deletion requests and compares the exact retained run IDs: missing authentication/CSRF, missing executor, invalid path, successful and repeated cleanup, and revoked sessions. Go authorizes and deletes in one transaction. `TestClearExecutorHistoryReferences` retains active runs, the latest non-skipped run and all snapshot/claim, notification, readiness and task-result references; a late DELETE failure rolls back earlier deletions and emits no database error text. Snapshot locks and referenced records remain unchanged. The frozen preview never mounts this write route. This is the history slice of M3 4.10, not acceptance of executor CRUD, task operations or the complete original UI.


## Task cancellation and fetch retry

`bash backend-go/compat/run-oracle.sh task-commands` compares 28 released HTTP responses plus task/plan states, immutable payloads and trigger counts. Synthetic cancellation states cover queued, retry-wait, running and terminal work; only the first two can be cancelled, and pending/approved/blocked plans cancel in the same transaction. The retry fixture creates a genuine scheduled fetch payload for source A of A/B, then explicitly marks it failed without running it. An administrator retry keeps A, rereads current configuration, clears old priority/request context and resets attempts using the current retry budget. Repeated requests join the same current task; changed configuration produces different work. Missing/disabled trackers or sources, non-fetch/non-failed tasks, invalid IDs, missing CSRF and revoked sessions are refused.

`TestAdminTaskCancellation`, `TestAdminCancellationRacesClaim` and `TestAdminFetchRetry` additionally verify live administrator identity, rollback after a late plan/trigger write failure, cancellation versus claiming, concurrent retry deduplication and reuse of an already running matching fetch. The original failed record is not reset or overwritten. These are HTTP/queue boundary tests, not upstream fetching or deployment acceptance; no worker or runtime is started, and the frozen preview does not mount these write routes.


## Manual executor requests

`TestManualExecutorHTTP` and `TestConcurrentManualRunsJoin` exercise the opt-in run endpoint, live administrator/CSRF checks, target freshness, Git-only refusal, duplicate clicks and rollback after a failed trigger write. No runtime call happens during enqueue. The supported snapshot reader still refuses unsupported configuration; this is not full executor management acceptance.

`workload-snapshot` compares newly generated manual request payloads with five released Kubernetes/Portainer tasks. `legacy-bindings` checks unchanged unique-image requests against released task reuse and rejects ambiguous image selection before reuse. `RT_RUN_SSH_ACCEPTANCE=1 backend/.venv/bin/python backend-go/compat/ssh/native.py` now begins at authenticated POST run, repeats that request, refreshes and approves the plan, then claims the same task. Four real DinD/SSH scenarios verify B alone changes, A's configuration/container ID/image ID/start time remain unchanged, restart settles without redeployment, and lost acknowledgement recovery never claims that restoring files restored containers. The original management UI remains unverified here.

`manual-windows` compares seven released manual enqueue operations, including persisted manual/immediate/maintenance-window modes, omitted window defaults, an explicit Asia/Shanghai window and duplicate requests. Configuration identities and complete payloads match. Write-boundary tests reject a changed window without consuming the old confirmation. Automatic window admission remains closed in this snapshot reader; manual support does not enable automatic writes. The four real SSH scenarios also pass with source executors in manual mode and override executors outside their allowed weekday. They still update B only and preserve A, including after lost acknowledgements and explicit recovery. Scratch directories, DinD and volumes are removed by checked cleanup.


## Snapshot reads and retention locks

`bash backend-go/compat/run-oracle.sh snapshot-locks` compares 43 released HTTP responses and retained lock states. It covers list/detail pagination, UTC and naive dates, large integers, legacy/verified/invalid integrity metadata, encrypted generic and SSH snapshots, runtime-specific secret masking, ownership, repeated lock/unlock, Cookie CSRF and revoked sessions. Ciphertext corruption is injected only after a valid paired startup copy is opened; this does not weaken startup validation. The list never contains recovery data; the detail returns a redacted independent view, not a usable recovery payload. SSH unlock remains rejected: its existing recovery verification must release the lock.

`TestSnapshotReadsHTTP`, `TestSnapshotLockHTTP` and `TestSnapshotRedaction` additionally check live administrator permissions, overflow-safe pagination, unchanged stored data, independent redaction and rollback after a failed lock write. These opt-in routes neither create tasks nor call runtimes, and the frozen preview does not enable lock writes. Original UI and rollback-preview integration remain separate M3 4.10 work.


## Executor list and status detail

`bash backend-go/compat/run-oracle.sh executor-history` additionally compares 17 list and 24 status-detail responses against 1.1.19, while retaining the 24 history responses. The fixture contains eight valid configurations across the five runtime types and eleven invalid target-mode/runtime combinations. Comparison covers search, pagination, empty results, stored health defaults, maintenance windows, nullable status, latest-run ordering, malformed IDs and unauthenticated requests. Target and window fields ignored by the released models are not leaked into the public response. These routes read saved data only; they do not borrow runtime clients or use deployment admission to filter list membership.

`TestExecutorListOwnership` covers verified, verification-required, conflicting and recovery-locked SSH projects without creating tasks or runs. `TestExecutorListAuthorization` exercises both list and detail through Bearer/Cookie authentication, changed administrator ownership and revoked sessions. Runtime-backed config reads and the original management UI remain separate, unfinished M3 4.10 acceptance.

`executor-history` also compares 24 administrator configuration responses when the runtime is unavailable. The saved configuration remains editable and the response contains `current_images: {}` and `current_image: null`. The opt-in live route rechecks the administrator, saved target and runtime material after an external read. `TestExecutorConfigurationRuntime` exercises the route through a loopback Portainer server, grouped image agreement/disagreement, mutation during reads, credential rotation, revoked sessions and no queue writes. Frozen `serve` does not mount it.

`RT_EXECUTOR_UI=1 bash backend-go/compat/run-oracle.sh executor-history` opens the 1.1.19 SPA in Chromium with its issued administrator session, clicks Edit and checks the config response and populated dialog. The loopback engine receives only the expected container inspect. Picker data is recorded from the release; this does not exercise saving or deploying.

With the same `RT_EXECUTOR_UI=1` flag, `task-commands` opens released task detail links and cancels a queued task or retries a failed fetch. `deploy-plan-http` refreshes a plan and approves its displayed fingerprint (202) or rejects it through cancellation (200). `executor-history` also searches history against the recorded released response and clears 11 eligible records; the other executor is unchanged. `snapshot-locks` locks and unlocks the same displayed snapshot and checks that no task was created. These are isolated browser-to-Go checks, not worker or deployment tests.

`manual-windows` with `RT_EXECUTOR_UI=1` clicks Run Now twice, gets the same task ID as the released enqueue and verifies the persisted payload with zero attempts. The snapshot panel additionally previews a Docker snapshot with a mismatched checksum, compares the complete released response, and checks confirmation stays disabled even with the correct executor name. This does not establish successful native engine recovery.

`engine-projection` compares eight private single-container recovery projections against the released `recovery_diff.project`, including the legacy image-only form, immutable image evidence, duplicate environment names and restorable network settings. Inspect-only IP addresses and container-ID aliases do not become desired configuration. These comparison inputs are not an HTTP response or authorization to restore.

For the same eight controlled live captures, the Go review HMAC matches released `build_review`. Container recreation or a changed masked environment value invalidates the old fingerprint. The public diff retains operations and paths; Go masks network alias values rather than showing them. This checks the comparison only, not native capture, Podman lineage, enqueue or recovery writes.

`snapshot-locks` now compares 47 HTTP responses, including Docker preview of a valid single-container snapshot with and without a requested diff, and a checksummed but invalid payload. Metadata-only preview validates the saved target without a live connection. With no engine comparison available, the UI receives a verified checksum but no confirmation fingerprint. The mutation path remains disabled for native engines.
