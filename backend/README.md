# ReleaseTracker backend

From the repository root, run `make run-backend` to migrate the database and serve the Go API on port 8000, or `make dev` to start the frontend too. See the [development prerequisites](../README.en.md).

- `DATA_DIR` defaults to `backend/data`. For testing, point it at a separate directory. Never run two servers against the same database.
- `make dbmate-migrate` runs the migrations in `backend/dbmate/migrations`. Back up the database and `system-secrets.json` together before upgrading.
- Run `make test-backend` from the repository root for the full Go race suite. Shared test fixtures live in `backend/testdata/`.
- From `backend/`, run `go test ./bootstrap` to check the management API and worker lifecycle, or `go vet ./...` for static checks across all packages.

For a mounted Kubernetes `certificate-authority`, mount a directory containing only public CA certificates read-only and set `RELEASETRACKER_KUBE_CA_DIR` to its container path. Embedded CA credentials need no mount.
