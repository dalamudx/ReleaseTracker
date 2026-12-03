# Go backend rewrite

Development branch: `feat/go-backend-rewrite`. From `backend-go/`, run `go run ./cmd/releasetracker serve` for the M1 skeleton on `127.0.0.1:18080`. Only the two health routes are registered: live returns 200 and ready deliberately returns 503 until storage and key preflight are implemented. The server opens no database, starts no worker, performs no migration and cannot replace the Python service. See `openspec/changes/rewrite-backend-in-go/tasks.md` for release gates.

- `compat/baseline/`: immutable Python 1.1.19 image, source and asset inventory, fresh install and restart check.
- `compat/inventory/`: mounted endpoints, frontend calls, jobs, integrations and release commands with milestones.
- `compat/fixture/`: generator and verified shape of a paired legacy DB/key/archive, using the original CLI.
- `compat/differential/`: two-database comparator, fixed clock and synthetic transport with per-request counts.
- `compat/benchmark/`: isolated resource-controlled workload and a measured reference report.
- `compat/templates/`: independent Go module; run its parity and Linux child resource tests separately.
- `compat/vectors/`: compare `bash backend-go/compat/run-oracle.sh vectors` to `backend-go/compat/vectors/release.json` with `diff`. A `canonical_utf8` JSON string decodes to the exact UTF-8 bytes hashed by Python, including literal backslash escapes. For approval, `hash_steps` contains each intermediate preimage. Compare the decoded objects field-by-field before comparing bytes; missing payload keys, explicit nulls, and array order matter. `comparison: null` means at least one input has no version order, not equality.
- `repository/sqlite/driver_test.go`: driver acceptance test. From `backend-go/`, run `CGO_ENABLED=0 go test -count=2 ./...`, `go test -race ./...` and `go vet ./...` using Go 1.26.10. Dependencies are pinned in `go.mod`/`go.sum`.

Selected `modernc.org/sqlite v1.64.0` over adding a CGO toolchain: independent connections, including a newly opened physical connection, enforce FK constraints via DSN pragmas. A second immediate transaction returns `SQLITE_BUSY`; WAL readers retain their snapshot while a writer commits. The native online backup of that reader reopens at the original committed generation with clean relationships; no copying of active database/WAL files. A timed-out recursive query leaves its connection usable. The 125 ms busy timeout and the synthetic schema in this test qualify driver features, not production policy. Production read-only preflight, backup/key pairing, and task semantics are separate gates.
