# Current-release selection oracle (1.1.19)

Run `bash backend-go/compat/run-oracle.sh current-view | jq -S .` and compare with `jq -S . backend-go/compat/currentview/release.json`. The pinned release creates an empty private database, a synthetic container source and a confirmed observation. It calls both original current-release route handlers and the original bound target resolver without starting any scheduler or contacting an external service. The last case changes the inventory generation on that private copy. Only reproducible, synthetic fields are included; run timestamps and authentication materials are not exported.

| Case | Latest / current view | Channel evidence | Executor deploy alias |
|------|-----------------------|------------------|-----------------------|
| New tracker | Empty / null | None | None |
| Confirmed `1.2.3` | `1.2.3` | Ready | `1.2.3` |
| Inventory generation changed | Still `1.2.3` | Pending / `awaiting_check` | **None** |

The last observation is display evidence, not write authority. A ready display row or a retained version number cannot substitute for fresh bound evidence. The raw stable config hash and six target coordinates also check Python-compatible serialization in Go (including CJK, a supplementary code point and HTML characters). This oracle is not proof that the full latest/current matrix, tracker API, or any worker is implemented.

## Open product decision: explicit channel vs coalesced row

The `two_sources` case observes independent synthetic nginx and haproxy artifacts with the same `1.2.3` version and different immutable digests. `stable-left` and `stable-right` are distinct, valid channel keys. With `tracker=isolated-pair&channel=stable-right`, the released `/api/releases/latest` handler returns **image-left** and its `sha256:bbbb…` digest. The released executor resolver bound to the right source returns **`sha256:cccc…`**, also confirmed by the source-specific selection. No executor is run. This is different from intentionally showing an older observation while its own channel is pending.

The original display projection groups equal version keys across sources. The filtered query picks a winner from those grouped rows, not necessarily the requested source's artifact. Strict response parity in M1 2.4 and page/executor agreement in M2 3.7 cannot both pass for this input without an explicitly approved exception. Recommended scope: keep unfiltered overview grouping and bound executor behavior unchanged; resolve **explicitly filtered** latest responses from the matching source/channel. Until decided, the Go current/latest HTTP surface is not accepted, and neither gate is checked.
