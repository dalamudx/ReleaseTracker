# Tracker management (1.1.19)

Run `bash backend-go/compat/run-oracle.sh tracker-management` from the checkout. The released FastAPI router receives admin requests against four synthetic trackers in an isolated container. Only its authentication dependency is overridden; storage, serialization and pagination are original. The Go test opens a paired frozen copy using `OpenPreview` and compares IDs, names, order and total count for all 16 HTTP pages. Search includes disabled sources and scalar JSON values, not JSON key names. SQLite `LIKE` wildcards and the released behavior for zero or negative limits are intentionally preserved. No read issues a cleanup write.

The oracle also records the complete response for each `/{name}` and `/{name}/config` pair plus a missing config response. This is a baseline for the next slice, not proof of a Go management HTTP endpoint or frontend acceptance.
