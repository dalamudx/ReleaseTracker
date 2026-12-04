# Persistent queue oracle (1.1.19)

From the repository root, run `bash backend-go/compat/run-oracle.sh queue | diff - backend-go/compat/queue/release.json`, then `(cd backend-go && go test -race ./repository/sqlite -run TestQueue)`. Both implementations use a newly migrated synthetic database, never a deployment connection or runtime socket.

At fixed timestamps, replay a duplicate keyed trigger and an unkeyed coalesced trigger, race the lease boundary, recover an interrupted attempt, close and reopen storage, defer without spending an attempt, then settle the second attempt. Compare persisted rows, including the exact Python payload string, attempts, due times, cleared ownership and trigger chronology. Random live-owner tokens are not compared. The independent two-connection race, rollback injection and mutation fences are covered by the Go tests. This is a repository contract, not permission to start a production consumer.

## Version-check ingress

`bash backend-go/compat/run-oracle.sh fetch-ingress` starts with a migrated database from the pinned release. It records 11 manual, scheduled and webhook enqueue calls (including a claimed task, repeated source IDs, invalid subsets and a configuration edit) and replays them against the same pre-enqueue database in Go. Task IDs, sorted payload bytes, trigger count, retry budget and resource keys must match. No webhook HTTP request is authenticated here and neither implementation runs an upstream check.

### Webhook deletion invalidates pending checks

The same command uses the released webhook store and dispatcher to queue one workflow check for a Git source and its linked image. It claims the task, then probes `prepare` without starting the attempt or finalizing the decision. With the hook active, the released worker would proceed. After the admin disables it, it returns `superseded/configuration_changed`. Deleting it removes its delivery and both refresh requests, **but not the task**. At that point 1.1.19 would again proceed: its receipt query now yields no rows. This does not resurrect tasks already settled as superseded. There are no upstream calls or deployments in this experiment.

The isolated Go candidate instead requires current receipt evidence for every requested source at admission. Active and disabled match 1.1.19; deleted stays superseded. This is an accepted upgrade exception: removing a hook must not restore eligibility. A manual check has no webhook dependency. Separately, `TestFetchAttemptFences` exercises the 30-second source cooldown, durable attempt, mid-fetch configuration edit, rollback at final settlement, lease expiry during commit and exclusive-startup cleanup. A successful source commit by itself does not publish a tracker target.

`TestReleasedFetchDispatch` replays the pre-dispatch database and compares task ID, exact payload (including a workflow tag), and dedupe key with the released dispatcher. Failing the receipt link rolls back the task and trigger; concurrent dispatchers create only one task. After reopening the DB, task settlement is reflected in both requests without repeating the fetch. No HTTP receiver or upstream provider is involved in that test.

### Fetch outcomes and recovery

`fetch-ingress` also runs ten released `FetchTasks.execute` attempts and replays their actual GitHub request sequence and raw HTTP responses through the Go release reader and multi-source fetch use case on pre-attempt database copies. Compare the outcome, retry policy, latest version, per-source run IDs and failures, tracker status, persisted task result/state and attempt count. Re-observing a release or changing only its notes is `no_change`; a new alias can be a change without a new highest version. A mixed 503/403 fails without retry, while 429/503 uses the longest requested delay. Only the current check may publish targets. A tracker-status write failure rolls back aggregate history and publication, not separately committed source evidence.

`TestFetchToDesiredQueue` stops the fetch worker after its first publication and desired dispatch but before fetch settlement. Reopening storage interrupts that attempt, defers the retry through source cooldown without charging another attempt, then settles the unchanged image as `no_change`. The queued deployment and trigger are not duplicated. This is a synthetic queue boundary, not an actual runtime update.
### Signed workflow to deploy queue

`TestReleasedFetchSignedFlow` starts from the released paired `hook-check` database before any delivery. POST an incorrectly signed workflow, a valid one, and its duplicate to the Gin handler. Only the valid workflow authorizes its repository and linked image. Dispatch and claim the real fetch, read closed GitHub/registry HTTP transports, publish and enqueue the selected digest. Reopen SQLite and settle both receipts without another deployment. A subsequent manual check with a moved tag and GitHub 503 keeps the previous display, records the image observation and rejects dispatch of the stale target. Retry successfully and only the new digest is enqueued. No deployment is claimed and no runtime socket is mounted.
### Signed events and a shared fetch

`TestReleasedFetchHTTP` replays 41 responses recorded from the released FastAPI router on an isolated SQLite database against the Gin receiver. The five valid provider/auth combinations cover GitHub, Gitea, Forgejo (including its Gitea header fallback) and both GitLab modes. Compare status, response JSON and the 15 resulting source requests including source identity. Five distinct trackers each dispatch one fetch. Additional Go checks cover the streamed body limit, the per-hook sliding window and no receipt after rejection. Only the test server mounts the write route.

Two independent hooks on one tracker can produce a single fetch. In the `pair-deleted` fixture, hook A is deleted after claim but before the first attempt. The released worker would accept the A+B payload using only B's remaining receipt. Go supersedes the old task and, in the same transaction, revalidates ownership, hook generation, tracker/source status and source identity. Only B's surviving receipt gets a fresh B-only fetch with current configuration. Failed relinking rolls back settlement; repeated finish and dispatch after reopen do not create another task. No upstream fetch or deployment runs in this experiment.

The replacement worker replay uses the real Go GitHub adapter with a mock server transport. Only B's URLs are requested: `503` with `Retry-After: 90` leaves no source history, then the second attempt records the release and the receipt points to the successful run. No deployment worker runs.

### Revocation after the fetch attempt starts

Webhook receipts authorize starting an attempt, not publishing its results. Disable or delete the hook in the released GitHub mock transport, after a running source run exists but before the response. 1.1.19 publishes `v2.0`. Replay the same frozen database using the existing owner and attempt: Go saves the source result, reconciles its tracker history, publishes the current row and settles the task without recreating a delivery. Publication still requires the full source run set, unchanged source configuration and an active lease. A later retry is a new attempt and needs current receipt evidence. No deployment worker runs.
