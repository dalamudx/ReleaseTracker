# Gitea, GitLab and Helm discovery (1.1.19)

Run `bash backend-go/compat/run-oracle.sh providers | diff - backend-go/compat/providers/release.json` from the checkout root. The pinned release runs with networking disabled. Only the HTTP transport is replaced; all data and tokens are synthetic. Replay with `(cd backend-go && go test ./internal/adapter/source ./repository/sqlite)`.

The 18 recordings check request order, escaped project paths, query parameters, authentication class, status, response shape and every returned release field. GitLab can fall back after an HTTP error if configured; Gitea cannot. Both can fall back after an empty release list. GitLab may keep a valid release without a commit if the per-tag lookup fails. A failed Gitea tag fallback returns **zero observations**, not proof that a version disappeared. A tag's commit date is never a release publication date.

Helm ranks by chart version before truncating, not by appVersion or time. A quoted index date is source creation time. An unquoted YAML timestamp triggers a TypeError in the released Helm tracker: this port likewise returns an error and no rows, not a locally inferred date or latest chart. Changing that rule would be a separately tested product fix.

Additional tests load all three kinds from SQLite, send their bound credentials only to the configured origin, and verify that refused or cancelled scans yield no candidate. Raw errors and response bodies are not returned. These are read-only source adapters; snapshots, history retention and scheduling are separate M2 acceptance steps.
