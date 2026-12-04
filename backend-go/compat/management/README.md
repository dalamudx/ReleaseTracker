# Tracker management (1.1.19)

`bash backend-go/compat/run-oracle.sh tracker-management` runs the released admin router in an isolated container and sends requests to the Go router backed by its paired frozen database copy. Both verify the same synthetic admin session issued by the original login service. The Go replay uses the issuing instance's timezone (UTC): 1.1.19 stores some session timestamps without an offset. The temporary token, DB and system key are not retained.

Compare the entire JSON body for sixteen list requests and four detail/config pairs. Fixtures include an actual ready container selection, a disabled source, a disabled tracker, nondefault fetch settings, Unicode, SQL wildcard search, zero/negative limits and an empty page. Search uses source configuration values rather than serialized JSON keys. Also check unauthorized, missing tracker and invalid integer responses. These endpoints read a single snapshot and never issue the 1.1.19 cleanup write. This does not exercise tracker editing or deployment.

The same authenticated replay covers twelve history queries and twelve selection diagnostics: visible history roots, active container aliases, source contributions, artifacts, prerelease filters, incompatible ordering families, named extraction failures, pinned tags and ownership errors. History and diagnostics only read; neither endpoint performs a fetch or changes a binding.

Seven manual-check requests also replay against a private writable copy. The authenticated operation and task receipt share a transaction. This includes a second click after a task starts, a revoked session and missing browser CSRF. `RegisterTrackerWrites` is not mounted on the frozen preview.

The released CRUD controls record creation, duplicate name, non-destructive channel edit (retains the source ID), refused rename, config readback, the released invalid-regex exception, deletion of an unbound tracker and the subsequent 404. These are reference responses for the Go write port, not completed Go CRUD parity.

## Removing a bound source

`bash backend-go/compat/run-oracle.sh source-removal` creates two container sources (A: nginx, B: haproxy) and saves a single-container executor bound to A through normal 1.1.19 admin endpoints. Only B has a confirmed image. Removing A via `PUT /api/trackers/removal` returns 200. The executor is still enabled with `tracker_source_id=NULL`. Running it through the API returns 202; its queued target has B's digest, with no explicit source ID. No deployment is claimed or run. The alternative of treating a valid old binding as permission to switch repositories has not been approved for Go.
