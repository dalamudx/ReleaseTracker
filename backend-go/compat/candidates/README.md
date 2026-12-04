# Current candidates and bound selections (1.1.19)

The fixture is a sequence, not 16 independent inventories. The release image records `save_candidates`, `refresh_selections`, `snapshots` and `bound_selection` outputs without creating audit history. Go applies each observation and its channel selections in one SQLite transaction. `candidate-readback` opens copies of the **Go-written databases** with the original Python models, verifies the displayed tag, logical version, aliases, state/reason and bound target, and checks all foreign keys.

From the checkout root:

```sh
bash backend-go/compat/run-oracle.sh candidates | diff - backend-go/compat/candidates/release.json
(cd backend-go && go test ./repository/sqlite -run '^TestReleasedCandidateLedger$' -count=1)
bash backend-go/compat/run-oracle.sh candidate-readback
```

The cases cover complete vs absent tag lists, alias confirmation, a moved digest, competing artifacts, an unconfirmed new winner, removal, an unpinned floating tag, incomparable families, chart vs application versions and a Git release retaining its previous display label. A pending snapshot can still display its previous tag without granting a target. Separate Go regressions roll back a malformed batch and exercise multiple channels, stale inventory and config, and the distinction between missing snapshots with and without a prior scan.

These tests do not exercise audit retention, the pre-inventory history bootstrap, remote deployment, or the fetch worker. This is partial evidence for M2 3.5 only.

## After actual 1.1.19 retention

`bash backend-go/compat/run-oracle.sh retained-readback` creates a paired instance, records three real registry history rows, selects the current release, and calls the released history cleanup with a retention count of one. It compares the recorded report to `retained_history.json`, then passes that exact database to Go. Both readers must see the same retained tag, displayed version/digest and bound tag. Seven subsequent fetch batches check that unchanged pruned observations stay pruned, while changes to version, digest, tag, quota or confirmation can legitimately create history again. Each Go case rolls back; no task is enqueued. `retained-history` records just the Python side.

The pruning in this rehearsal is done by 1.1.19, **not** by Go. It tests Go's pre-fetch audit admission against a real pruned database, not the Go pruning implementation.

## Channel pattern compatibility gate

```sh
bash backend-go/compat/run-oracle.sh channel-patterns | diff - backend-go/compat/candidates/channel_patterns.json
```

The released save route runs against a migrated synthetic DB; only the scheduler refresh is mocked. The preview route, snapshot refresh, current page, bound target and `deployment_version_evidence.channel_accepts` use 1.1.19 code. There are no remote operations. With `1.0` and `2.00` in inventory:

- A literal exclusion, a valid backreference and a valid lookahead all exclude `2.00`: preview, page and binding return `1.0`. The latter two are valid **legacy configurations**, not invalid patterns to disable simply because Go's standard regexp cannot compile them.
- The save route also persists `[` (invalid syntax) and `a{300}` (above the release's bound of 256). Preview returns 422; the stored channel still publishes a `ready` snapshot for `2.00`, but the evidence predicate accepts neither tag. This is not evidence that any deployment was or would be executed.
- A valid exclusion that matches nothing leaves both tags eligible and selects `2.00`. Do not confuse this with an invalid exclusion.

The rewrite uses the released rule dialect at preview and target selection. An invalid legacy rule leaves that channel pending with a field diagnostic; its previous payload, if present, is for observation only. It does not block a valid explicit sibling binding. No upgrade edits the stored rule. The branch's existing Python create/update endpoints now call the same released compiler as Python preview, before persistence. Go tracker-management writes are not enabled in the isolated preview and must use `channelrule.Compile` when ported in M2 3.7.

```sh
bash backend-go/compat/run-oracle.sh version-preview | diff - backend-go/compat/candidates/version_preview.json
```

The 12 released HTTP-handler vectors cover the full response, not just the winning tag: duplicate tags, display groups, version families that cannot be compared, pinned aliases, named extraction, lookahead, backreferences and errors. Go intentionally includes the offending field in its 422 response. The Go repository regression seeds an old `ready` row with a valid revision **for the invalid config hash**. It checks a frozen read, refresh, correction, untouched source config, sibling binding, and an invalid pre-inventory fallback. No deployed workload or queue is involved.

## Retention with active tasks and merged history

`RT_PROTECTION_READBACK=1 bash backend-go/compat/run-oracle.sh retention-protection` compares the released cleanup to `retention_protection.json` and tests Go against an online backup of that same synthetic database (including its original key). `go test ./repository/sqlite` also replays the recorded task references without an image. A deploy payload references `1.0` by history ID and a parked recovery result references `2.0` by image digest. With an ordinary quota of one, the released cleanup keeps `1.0, 2.0, 3.0`, then `2.0, 3.0`, then only `3.0` as the two tasks settle. Running fetches and terminal deployments do not protect obsolete history.

In the merged variant `2.0 → 1.0 → 3.0`, the active recovery also protects the intermediate parent after the deploy settles. Go matches the released versions retained, deletion/protection counts and foreign-key check. The task rows remain unchanged. Forcing the final DELETE to fail rolls back earlier link removals. This is the merged-history phase, not the full per-channel quota algorithm or a live maintenance worker.

## Per-source and channel history quota

`RT_QUOTA_READBACK=1 bash backend-go/compat/run-oracle.sh retention-quota` runs the released cleanup on isolated databases, replays Go on their pre-cleanup backups and compares history IDs, links, current rows, tombstones, observations, aliases, foreign keys and counts. The cases cover overlapping and distinct subsets, two sources with the same channel name, legacy grouping, source observations in the last successful fetch, and selection/legacy projection fallback. Stale snapshots preserve their last displayed audit reference, not an obsolete row in the physical current table. The test repeats cleanup, checks that tasks and candidate inventory are unchanged, and forces a rollback after writing tombstones.

**Integrity exception:** In a valid fixture with a parked recovery referencing `2.0 → 1.0`, limit 1 and a different current winner `3.0`, 1.1.19 deletes `1.0`, leaving a dangling foreign key. Go keeps all three until recovery settles, then prunes to `3.0`. Go preflight rejects the already damaged original: it never invents a parent or changes a live database. This is a transaction-level test; it does not start a worker.

The same frozen violation also exercises two **distinct** released recovery paths: the 1.1.19 orphan repair clears the dangling parent and leaves the parked recovery `needs_attention`; creating a regular archive prunes only its snapshot and restoring that archive to a new directory cancels the old intent. Neither reconstructs the deleted parent. Go preflight accepts fresh, frozen copies of both repaired databases, rejects the untouched damaged copy, and never runs the repair implicitly.

## Pre-inventory source bootstrap

`bash backend-go/compat/run-oracle.sh source-history` also exports a second database after the released audit writes. Go reconstructs the inventory from that same history, then checks again after the container's alias pointers are removed. The 14 comparisons cover five source types, a container with observations only, and a never-checked source. They compare candidate coordinates/confirmation, displayed tag, state/reason, exact selection revision and bound digest. Neither the release nor Go records a registry LIST during bootstrap. Normal tests also inject a failed selection insert, reject a partially missing ledger, and ensure a check of C cannot initialize A from history or block B/C. The frozen preview does not bootstrap on read.

`retained-readback` additionally removes only the inventory and snapshots on an isolated copy after released retention has removed two of three audit rows. Both implementations rebuild only `3.0`, with the original digest. The released binding reader still returns `3.0` if its supporting alias is subsequently deleted, until selection refresh. Go checks bootstrap-origin container evidence on read: even with the stored `ready` revision untouched, the page keeps the last version and both explicit and legacy manual targets are unavailable. This does not invalidate an observed (registry-checked) inventory when audit history is pruned.

## Source audit writes

`bash backend-go/compat/run-oracle.sh source-history` migrates a new 1.1.19 database, snapshots it before observations, and replays 16 writes on the independent Go copy. At every step it compares returned immutable IDs and every column of history, aliases and both run-observation tables (JSON metadata as objects), including first/last timestamps. The inputs exercise all five providers, revised Git notes, same-tag republishing, a missing manifest, same-digest metadata enrichment and deliberately raising a tombstone quota. Run `go test ./repository/sqlite -run TestSourceHistoryRollbackAndOwnership` in `backend-go` for the late-write rollback and mismatched/finished run checks. Source evidence is not a new tracker projection or a deploy authorization.

## Tracker history merges

`bash backend-go/compat/run-oracle.sh tracker-history` runs six checks through the 1.1.19 scheduler with only the upstream fetchers replaced. An image is observed first, then two Git sources arrive; the image tag is republished, and the primary source is changed while a parked recovery still refers to its former history. Go replays each tracker-history upsert and merge on its own pre-operation copy. Both tables, returned IDs and creation flags are compared; the protected task is unchanged.

One intentional difference: when the newly selected primary was itself previously merged, Go clears its old parent **in the merge transaction**. The released scheduler can otherwise produce `A → B → A`: neither row appears as a root even though another row still displays the same version. The released relationship audit and orphan repair do not detect it; restoring a regular archive cancels the old intent, but preserves the cycle. Both Go preview and queue opening reject this state as `preview_history_merge_invalid`. They do not choose a root, delete evidence or resume work.

To diagnose without writes, run `sqlite3 -readonly /path/to/frozen/releases.db < backend-go/repository/sqlite/invalid_history_merges.sql` on a **frozen copy**. The columns are the affected row ID, tracker ID, and parent row ID. This includes descendants of cycles and cross-tracker parents, not just the cycle members. An empty result proves only this check. Keep the database and its paired secrets; do not assume restoring a backup containing the same rows repairs it.

The replay also compares the correlated release, ordered source/history IDs and primary member at each step. Four additional baselines distinguish exact older digest → its original history, missing digest → newest matching tag in the **same source**, two container sources with different digests → two artifact groups, and a Git release matching both → one logical group with **no unique digest**. Only the transient `Release.created_at` stamped afresh by 1.1.19 on every read is excluded. None of these display-level rules authorizes deployment.

The same run captures the released canonical rebuild **inside the connection that has the uncommitted source observations**. Go rebuilds `canonical_releases` and `canonical_release_observations` on that copy, comparing every column, including IDs, creation timestamps and primary roles. For a digest with several aliases, only an unambiguous, non-floating repository tag can attach it to a logical release. The rebuild is not itself a successful tracker check or a deployment request.

The replay includes source replacements with the actual inputs from the released scheduler. It compares the returned observation IDs, every source observation (including decoded metadata), and both canonical tables after replacement. A separate failure-injection test aborts the last link insert and verifies the old digest and push time survive together; a successful digest change drops the old push time and clearing this source leaves its neighbor intact.

### Whole-check history reconciliation

`bash backend-go/compat/run-oracle.sh tracker-history` replays eleven released scheduler checks from the database just before the first tracker-history write. The Go coordinator receives the source run IDs, observed candidates and source-audit identities, not the released tracker-history write instructions. It must reproduce both history tables in full, including the existing documented exception preventing a merge cycle. Input runs are deliberately reversed to check that completion order cannot choose the primary source. The same coordinator now runs in fetch publication before retention and the final lease check. Successful source evidence survives a failed sibling; publishing an incomplete target does not.
### When a checked tracker publishes

`tracker-history` covers 28 source replacements, 34 canonical rebuilds, ten projection calls and five partial-check checkpoints in 1.1.19. Go replays the inputs **before** the first selection refresh. For checked sources the complete channel rows must match the released output; for unchecked sources they must match the input. The known cyclic input is still rejected on open. A final-insert failure rolls back both selection and projection changes.

The released queued-check scenario uses three Git sources of one tracker. “Target” is the bound-selection lookup, not a deployment or an executor write.

| Requested sources and response | Persisted current version | A target | B target | C target |
| --- | --- | --- | --- | --- |
| A, B, C all return `1.0` | `1.0` | `1.0` | `1.0` | `1.0` |
| A returns `2.0`, B fails; C not requested | `1.0` | none | `1.0` | `1.0` |
| Only C is checked and still returns `1.0` | **`2.0`** | **`2.0`** | `1.0` | `1.0` |
| Only A is checked and returns `2.0` | `2.0` | `2.0` | `1.0` | `1.0` |
| A, B, C all return `2.0` | `2.0` | `2.0` | `2.0` | `2.0` |

**Approved Go difference:** a partial check publishes nothing. After a successful check only its requested sources may publish; all other channel rows remain unchanged. Thus after the C-only check the persisted version is `1.0`, A has no target and B and C still select `1.0`. A successful A-only check may then publish `2.0` without B. A superseded run cannot publish newer inventory. `TestScopedContainerPublication` follows these steps on one database across a restart and checks each container's own tag, digest and selection revision. No runtime write or deployment is involved.

### Executor binding readback

`bash backend-go/compat/run-oracle.sh binding-readback` exports four Go snapshots, lets 1.1.19 save and resolve actual executor configurations, then has Go read the same databases. Seven cases cover single image, Helm (chart `2.0.0`, app `1.0`, chart digest `abc` but no image digest), cross-tracker grouped services, and four phases of the scoped retry. Manual resolution retains the configured service order and unavailable bindings; the automatic vector sorts by tracker first. The comparison checks the full ready target payloads and compact ASCII JSON revision, not just visible versions. Rechecking either tracker in the cross-tracker group leaves its revision unchanged. Older configurations without an explicit binding or a backfilled selection are not covered by this reader.

A projection is **not** write authorization. In the following readback the released desired-state publisher consumes Go selections under the approved scoped rule. `A1`, `B1`, `C1` are different image digests for the same tag `1.0`; `A2` is A's newly observed `2.0`.

| Input stage | Freshly resolvable bindings | 1.1.19 stored desired targets | Isolated automatic request |
| --- | --- | --- | --- |
| All three succeed | A1, B1, C1 | A1, B1, C1 | Not dispatched |
| A changes, B fails | B1, C1 | Prior A1, B1, C1 still pending | Old revision queues A1, B1, C1 |
| Only C succeeds, C unchanged | B1, C1 | **New revision** for B1, C1 | Queues B1, C1 with policy still configured for A/B/C |
| Only A succeeds | A2, B1, C1 | A2, B1, C1 | Not dispatched |

The two requests use the released `DeployTasks.enqueue`, in disposable copies with a disabled synthetic connection. Each duplicate joins the same queued task. No task is claimed and no runtime is mounted. This proves queue payload contents, **not** that either request could pass review or perform a write.

**Approved grouped behavior:** after a successful relevant check, publish and queue the available B/C subset even if neither image changed. Keep A/B/C configured; the task's target list is B/C only. The previous A/B/C snapshot is not evidence for A. Queue nothing for an empty vector; reintroduce A only when it has a valid selection. Approval, schedule, runtime identity and write-boundary checks still apply to the actual submission.

The Go check now updates affected explicitly bound executors **inside the same transaction** as the channel/page projections. The released reader compares that result to its independently republished desired row in all four stages. Go replays seven saved desired payloads/fingerprints/revisions, including a completed legacy revision rebase without rearming it. Queue admission checks the current selection, full policy bindings and requested coordinates in the immediate transaction *before* trigger deduplication. Replaying the released pending A/B/C request while A is stale is rejected; deleting and recreating the B/C request yields the exact released task payload. This check protects enqueue, not a later adapter mutation. A failure at the final desired-state update also rolls back earlier channel updates.

### Durable desired-to-task handoff

Run `bash backend-go/compat/run-oracle.sh binding-readback`. Seven paired snapshots cover single-container, Helm, Compose, cross-tracker bindings, a partially failed check, and the subsequent C-only/A-only checks. The reference captures the released service's request *before* queue insertion. The Go builder derives the config fingerprint, health snapshot, conservative mutation key, policy bindings and target vector from the paired database, not the recorded request. Compare the exact sorted payload, trigger/resource/dedupe keys, label and retry budget. The partial check must reject the stale vector instead of matching the released unsafe request. Concurrent builders create one task. Failing the final desired-state bookkeeping write rolls back the enqueue. Reopening before admission, after a known pre-write failure, and after terminal settlement cannot double-submit it. New pre-write retries use fresh keys after 300 and 600 seconds (maximum two); missing write evidence after an attempt is not a retry permit.

The queue-only snapshot reader covers immediate, explicitly bound native container/Compose (Unix socket) and in-cluster Helm models with no connection secrets, no maintenance window and no custom health probe. It supports both the old persisted readiness-off default and newly saved readiness-on models. It does not inspect a runtime; the mutation resource key stays global. Other profiles are left pending, not downgraded. This is not the full M3 executor/health/identity implementation, and no production worker is enabled. `TestFetchToDesiredQueue` stitches together manual and scheduled fetches, mock OCI tag-list and manifest responses, source and tracker history, checked publication, reopen and task dispatch on one synthetic DB. The unchanged image leaves exactly one queued deployment, zero deployment attempts and zero executor runs.

**Returning digest.** `repeated_revision` replays one executor and tag (`1.0`) at A, B and A with synthetic terminal receipts and no adapter. 1.1.19 clears the third pending target using the first A's success. Go uses the latest confirmed A: the prior A task ID separates this occurrence's trigger, payload, frozen settings and retry budget. The target coordinates and digest do not change meaning. A duplicate tick or restart reuses this occurrence; a prior success/approval does not settle it. Actual deployment remains subject to ordinary runtime diff, policy, window and admission checks.
### Legacy single-container requests

`bash backend-go/compat/run-oracle.sh legacy-bindings` mounts only a synthetic Go snapshot and keys in a network-isolated 1.1.19 container. Three sources have the same `1.0` tag but distinct digests: A ends `0095`, B `009f`, C `00a9`.

| Stored single-container binding | 1.1.19 manual target | 1.1.19 automatic task |
| --- | --- | --- |
| No source, channel `stable`, no configured aggregate stable channel | None | None |
| Explicit never-observed source, no configured stable channel | None | None |
| Explicit never-observed source **with** a configured stable channel | A's digest | Attributes A's digest to the never-observed source |
| Neither source nor channel | Aggregate winner, A's digest | None |
| B with current stable selection | B's digest | B's digest |

For the no-source/no-channel row, the released `POST /api/executors/{id}/run` returns 401 without credentials and 202 with a real synthetic administrator session. Its persisted manual task has `source_id=null`, `channel=null`, and A's digest. The test mounts no runtime and never claims the task: this is not evidence that a runtime write would succeed.

Go does not borrow an image for a never-observed explicit source. For a manual single-container executor with neither source nor channel, Go resolves the released aggregate winner, then checks the selected tag against the enabled container sources **before** inserting or joining a task. Distinct digests require an explicit source; an unknown digest or stale-only evidence cannot authorize the request. Three 1.1.19 database replays cover conflicting digests, a single source, and matching digests from different sources. Non-conflicting task payloads retain the released bytes. The Go test also rebinds a conflicting executor to B: the old unbound coordinates are rejected, and B's own selection is accepted. No runtime is contacted. For the legacy fallback before and after backfilling retained history, see [pre-inventory bootstrap](#pre-inventory-source-bootstrap).

**Binding is validated before save.** The released authenticated executor API returns 400 for both a missing source ID and an explicit GitHub source ID on single-container creation. A container source on an enabled channel is accepted. Trying to edit that executor to select the GitHub source also returns 400 and leaves its original binding intact. A Helm release binds a Helm source instead; neither target mode binds a GitHub release.

**The Git-only `202` is a storage-level counterexample, not a supported configuration.** The oracle deliberately bypasses the save route and inserts an unbound executor with `save_executor_config`. Only then can the released run endpoint queue `["2.3.4", null]`; the single-container pre-adapter guard reports `tracker source binding missing`. Go rejects that same request before creating or joining a task and asks for an enabled image source. A Git tag or commit is not an image. No engine socket or worker is involved.
