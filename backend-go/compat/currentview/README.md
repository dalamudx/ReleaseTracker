# Current-release selection oracle (1.1.19)

Run `bash backend-go/compat/run-oracle.sh current-view | jq -S .` and compare with `jq -S . backend-go/compat/currentview/release.json`. The pinned release creates an empty private database, a synthetic container source and a confirmed observation. It calls both original current-release route handlers and the original bound target resolver without starting any scheduler or contacting an external service. The last case changes the inventory generation on that private copy. Only reproducible, synthetic fields are included; run timestamps and authentication materials are not exported.

| Case | Latest / current view | Channel evidence | Executor deploy alias |
|------|-----------------------|------------------|-----------------------|
| New tracker | Empty / null | None | None |
| Confirmed `1.2.3` | `1.2.3` | Ready | `1.2.3` |
| Inventory generation changed | Still `1.2.3` | Pending / `awaiting_check` | **None** |

The last observation is display evidence, not write authority. A ready display row or a retained version number cannot substitute for fresh bound evidence. The raw stable config hash and six target coordinates also check Python-compatible serialization in Go (including CJK, a supplementary code point and HTML characters). This oracle is not proof that the full latest/current matrix, tracker API, or any worker is implemented.

## Compatibility exception: explicit channel vs coalesced row

The `two_sources` case observes independent synthetic nginx and haproxy artifacts with the same `1.2.3` version and different immutable digests. `stable-left` and `stable-right` are distinct, valid channel keys. With `tracker=isolated-pair&channel=stable-right`, the released `/api/releases/latest` handler returns **image-left** and its `sha256:bbbb…` digest. The released executor resolver bound to the right source returns **`sha256:cccc…`**, also confirmed by the source-specific selection. No executor is run. This is different from intentionally showing an older observation while its own channel is pending.

The unfiltered overview still groups equal version keys across sources. When `/api/releases/latest` explicitly names a channel, Go derives the returned identity, digest and source metadata from that channel's observation before grouping. The legacy response shape, unfiltered overview and executor bindings are unchanged. The differential checks the old/new identities explicitly instead of ignoring these fields. Pending observations remain display-only.
