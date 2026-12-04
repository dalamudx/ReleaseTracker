# GitHub discovery, 1.1.19 baseline

Run `bash backend-go/compat/run-oracle.sh github | diff - backend-go/compat/github/release.json`, then `(cd backend-go && go test ./internal/adapter/source)`. The published image has no network and uses its own tracker/filter code. Only HTTP responses and credentials are synthetic. Each case records method, destination, GraphQL variables, status, response, and the normalized upstream fields. Local observation timestamps are deliberately excluded.

The Go tests replay all nine conversations, including optional commit lookup failure, lightweight and annotated tags, absent releases, and filtering before tag fallback. Modes are not interchangeable on error. For a tag the commit time is source creation, not release publication. API authentication is sent only to the fixed GitHub HTTPS origin (including redirects and tag commit lookup); a foreign optional commit URL cannot receive it. No provider response body is an error message.

This tests a source adapter, not a scheduled fetch or persistence. No preview worker is started.
