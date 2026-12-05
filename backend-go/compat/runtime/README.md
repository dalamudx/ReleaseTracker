# Runtime material (1.1.19)

`bash backend-go/compat/run-oracle.sh runtime-material` seeds a network-isolated released database and runs the released credential materializer and adapter fingerprint calculation. Only fingerprints and expected issue codes are compared; secret values, decrypted JSON and URLs are not printed. The database and matching key are temporary.

The matrix covers eight valid configurations (all five runtime types, Podman using a Docker credential, and legacy inline material) plus missing and incompatible credential IDs. A bound credential replaces inline secrets rather than supplementing them. A legacy token populates the credential's `token` field only when that field is absent. `TestRuntimeMaterialRotation` also checks rereads, disabled connections, revoked bindings and malformed encrypted data. This gate does not validate remote identity, open any connection, authorize deployment, or test adapter retirement.
