# Gonja qualification (M0, not the production renderer)

From the root: `set -o pipefail; bash backend-go/compat/run-oracle.sh templates | diff - backend-go/compat/templates/release.json`. In this directory run `go test -count=1 -v ./... && go vet ./...` on linux/amd64. The candidate is locked to `github.com/nikolalohinski/gonja/v2 v2.10.0` in this experiment module, not linked into a service.

All **17** reference cases agree on success/output bytes or rejection. They cover the English/Chinese release and health messages, trimming and macros, eight allowed filters, undefined data, unknown filters, external template rejection, a 513-byte title, restricted multiplication/power, and literal stars. Two differences found in the unadapted candidate:

- Default Go JSON decoding changed both health messages (`38` → `38.0`). Preserve integer vs float tokens when constructing the context.
- Jinja rejects `*` and `**` operators; restricting control structures/filters alone does not. Reject `Multiply`/`Power` from the engine's synchronous token stream (even inside control structures); do not reject ordinary text, quoted stars or comments. This gate does not treat arbitrary input as trusted.

Linux subprocess qualification uses the same test executable, an empty application environment, bounded JSON input, capped output, CPU hard limit 2 seconds and `RLIMIT_DATA` 256 MiB. The latter bounds private data allocations on this Linux target, **not total address space or aggregate service RSS**. The parent kills and reaps at 4 seconds. Synthetic memory/CPU exhaustion and wall-clock timeout each terminate only the child; a fresh child renders normally immediately afterwards. No external integrator or user template was exercised. M4 must wire the real JSON-only subcommand, whitelist public context, limit concurrency to two, validate full editor/error contracts and run on the release image. These M0 tests prove the approach, not general sandbox security.
