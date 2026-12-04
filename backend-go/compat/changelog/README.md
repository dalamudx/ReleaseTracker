# Custom release notes (1.1.19)

`set -o pipefail; bash backend-go/compat/run-oracle.sh changelog | diff - backend-go/compat/changelog/release.json` records the released scheduler's calls using a mock transport. In `backend-go`, run `go test ./internal/adapter/source -run 'Changelog|Notes' -count=1` to replay them. No real accounts, repositories or network credentials are involved.

Only the configured notes source fetches repository files with its own credential. Other sources keep the release but drop its body and changelog URL; ordinary release notes remain untouched. The 20 cases compare request URL, authentication scheme, content negotiation, extracted section and retained version. An individual file, heading or template failure yields a warning without discarding other releases. Caller cancellation still interrupts the scan. Errors omit upstream bodies and credentials.

Tested template behavior includes the five documented string fields, escaped braces, string indexing, nested width/precision and string conversions. Go bounds template expansion to 8192 bytes and does not expose runtime objects. These are repository notes, not the notification Jinja template engine. This replay exercises the extraction path, not a running fetch worker or production queue.
