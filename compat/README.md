# Compatibility checks

These tests are not part of the server or its image. Run commands from the repository root. Use a disposable host for runtime tests; never mount live data or a business runtime socket.

- `bash compat/rc-smoke.sh`: build the image, upgrade a fresh 1.1.19 volume and check the SPA and shutdown.
- `bash compat/run-oracle.sh preflight`: compare against the pinned release image. See the individual fixture directories for other cases.
- `bash compat/fixture/run-live.sh handshake`: run the loopback SSH check. The SSH and Portainer harnesses use `uv` and a pinned fixture from Git history in a temporary directory. Use a full checkout and a writable `/data/temp`.
- `cd compat/templates && go test ./...`: run the independent template compatibility suite.
