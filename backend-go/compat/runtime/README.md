# Runtime material (1.1.19)

`bash backend-go/compat/run-oracle.sh runtime-material` seeds a network-isolated released database and runs the released credential materializer and adapter fingerprint calculation. Only fingerprints and expected issue codes are compared; secret values, decrypted JSON and URLs are not printed. The database and matching key are temporary.

The matrix covers eight valid configurations (all five runtime types, Podman using a Docker credential, and legacy inline material) plus missing and incompatible credential IDs. A bound credential replaces inline secrets rather than supplementing them. A legacy token populates the credential's `token` field only when that field is absent. `TestRuntimeMaterialRotation` also checks rereads, disabled connections, revoked bindings and malformed encrypted data. This gate does not validate remote identity, open any connection, authorize deployment, or test adapter retirement.

## Read-only runtime probes

`bash backend-go/compat/run-oracle.sh runtime-portainer` replays eight released endpoint conversations. A read timeout retries; a connection refusal, rejected credential, non-array response or HTTP 503 does not. A separate loopback test rotates the database material while an operation is in flight and verifies that a redirected origin receives no credential.

`bash backend-go/compat/run-oracle.sh runtime-kube` creates four credentials and four connections via the released administrator API. It invokes namespace discovery with the saved ID, against a loopback HTTPS server with a task-only CA. The server checks the selected bearer on each request. Default and overridden contexts, sorted unique names and forbidden credentials match the Go adapter. `TestKubeUsesBoundClientCertificate` separately exercises verified client-certificate auth on Go. No workload or namespace is created or mutated.

`runtime-kube` also replays administrator HTTP discovery against a copied released database. Four saved Kubernetes connections, eight Kubernetes form variants, five Portainer form variants, a revoked session and a missing CSRF token are checked. Invalid credential choices and rejected sessions make no upstream request; TLS identity and the outgoing credential are verified on loopback. `RegisterRuntimeDiscovery` is for live administrator routes only and is intentionally absent from frozen `serve`.
**Mounted Kubernetes CA:** mount a dedicated directory containing only public CA certificates read-only, and set `RELEASETRACKER_KUBE_CA_DIR` to its absolute path inside the Go container (for example `/run/releasetracker/kube-ca`). To preserve an existing absolute `certificate-authority` path, keep the same mount point. Relative references resolve inside this directory. Leaving the setting unset disables file references, not embedded CA or explicit in-cluster auth. Each namespace read opens the CA under the configured directory and establishes fresh verified TLS; a missing or invalid file fails the request without falling back to system trust. Relative projected-volume symlinks inside the mount work. This setting does not permit client key, certificate or token file references, external authentication programs or a process-default kubeconfig.

## Kubernetes workload review

`bash backend-go/compat/run-oracle.sh workload-plan` records the released adapter's patch arguments using a synthetic Kubernetes client. Go reads a loopback TLS workload using the configured namespace and compares the image patch, UID and resourceVersion across Deployment, StatefulSet and DaemonSet. `workload-snapshot` compares three release-created executor models and manual binding coordinates against Go on the same database. Neither command sends a Kubernetes patch.

**Binding policy:** 1.1.19 could change an explicit `imagePullPolicy: Never` to `Always` for a republished tag without a fresh manual approval. The replacement blocks that change unless `target_ref.allow_never_pull_override` is `true` for that workload executor. Existing and new bindings default to off. The switch is not global, does not enable fetching for unrelated services and does not bypass review or native concurrency checks. `workload-plan` exercises both the blocked default and the opt-in patch matching 1.1.19.
## Native engine transport

`bash backend-go/compat/runtime/isolated-podman.sh` creates a disposable Podman graph and Unix service socket without opening a host business socket or creating a container. The Docker-compatible `/version` and versioned native libpod endpoint are distinct. HTTP 403/404 or invalid native payloads do not qualify as native access. Tests also establish TLS with a synthetic CA and client identity. Discovery is read-only; it does not prove container ownership or implement update/recovery.

**Approved change from 1.1.19:** the Go backend requires TLS for direct Docker/Podman TCP connections to an IP address. The server certificate must chain to a trusted CA and list the dialed IP in an **IP SAN**. A DNS SAN (even one spelling the IP) is not a substitute. There is no alternate server-name setting or plaintext fallback. Reissue a DNS-only certificate with the correct IP SAN or switch the endpoint itself to a matching DNS name. This does not change Unix sockets or Kubernetes CA mounts.

### Live K3s: admitted workload image updates

Run `RT_RUN_K3S_ACCEPTANCE=1 bash backend-go/compat/runtime/isolated-k3s.sh` only with authorization to create a disposable namespace in the selected kubectl context. Requires kubectl, skopeo, jq, openssl, Go, a schedulable linux/amd64 node and access to Docker Hub. No existing application database, release, workload, service or host socket is used. The Go runtime account has only named get/patch on the fixture Deployment and list on Pods and ReplicaSets in that namespace. Cleanup checks a random ownership label before namespace deletion.

Set `RT_K3S_KIND=StatefulSet` or `RT_K3S_KIND=DaemonSet` to exercise those controllers instead. The runner restricts scheduling to one ready, untainted linux/amd64 node even for a DaemonSet. The namespaced credential may patch only the named fixture of the chosen kind. Deployment Pods must trace to the correct ReplicaSet and Deployment; StatefulSet and DaemonSet Pods must name the workload UID as their controller. All three were tested in separate disposable namespaces for a forward and a reverse update. `bash backend-go/compat/run-oracle.sh workload-rollout` compares 21 controller states with the released readiness function; OnDelete and partitioned rollouts do not report automatic convergence.

The runner resolves two nginx indexes and verifies the linux/amd64 manifest bytes. Fetch replays the registry coordinates in an isolated database; kubelet runs real images. The forward update uses the `1.28` tag and its recorded index digest; the return uses the original `1.27` index pin. A fixture administrator approves the exact review before the UID/resourceVersion-conditional patch. After reopening the database, Go checks the controller, Pod ownership, ready replicas and running manifest before settlement. Kubectl independently checks the reported digest against the registry. The reverse change is a second admitted deployment, **not** a product recover task. No production worker is enabled.

Earlier live coverage exercised two pinned nginx platform manifests through Deployment generations 1→2→3. The multi-platform run accepts the exact recorded index reported by the runtime as direct evidence. If the runtime reports a different platform manifest, the verifier uses only the service's bound container source to read the immutable index, checks the response SHA-256, and follows bounded nested indexes. No config blob, current tag response or Pod-supplied URL can establish membership.

### When the registry cannot verify the running manifest

`bash backend-go/compat/run-oracle.sh workload-digest` exercises the **released** one-shot readiness probe, with a synthetic owned Ready Pod, a stable restart count, matching controller counts, an observed platform digest different from the selected digest, and three possible registry membership answers. It stubs cluster reads and the registry verdict, not the readiness decision. There is no write or live registry outage in this experiment.

| Reference in the Pod template | Membership confirmed | Confirmed not a member | Membership unknown |
| --- | --- | --- | --- |
| `nginx:stable` + recorded target digest | healthy | unhealthy | **healthy** |
| `nginx@sha256:…` | healthy | superseded | **unknown** |

**Approved upgrade difference:** an unknown membership verdict never proves success, for either image reference. The observer retries reads until its existing deadline. If still unknown, the task becomes `needs_attention` with `image_digest_unverified`; it does not submit another deployment. The isolated K3s test also replays a platform digest against saved registry bytes in a copy of the real post-submit database. A simulated 503 and an advanced clock exercise recovery and deadline settlement without taking a registry offline. This replay is separate from the live Pod evidence.
