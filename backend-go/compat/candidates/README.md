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

Open decision for genuinely invalid legacy patterns: preserve the `ready` display/binding inconsistency, or mark just that channel invalid, show the previous observation separately, and withhold its bound target until corrected. The latter is recommended. Do not rewrite source configuration on upgrade, substitute a different pattern dialect, or enable writes on the strength of a saved `ready` row.
