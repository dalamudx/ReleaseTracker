# Bound Helm release acceptance

`RT_RUN_HELM_ACCEPTANCE=1 bash backend-go/compat/helmrelease/isolated.sh` creates and removes one owner-labelled namespace, a scoped service account, a ConfigMap-only chart and Helm's native release Secrets. Requires explicit authorization for the selected cluster, `kubectl`, Helm 3, Go, jq and the pinned 1.1.19 oracle image. There are no production release names, hooks or workers in this fixture. Values, manifests, tokens and kubeconfig remain private.

The adapter reconstructs only the allowed kubeconfig context; no ambient kubeconfig, auth plugin, arbitrary certificate file or inherited Helm driver is used. `status` and `get metadata` must agree. Stored values and manifests are revision-pinned; metadata is checked again after both reads. A true no-op consumes no write checkpoint. A changed archive must match the admitted SHA-256 and chart name/version before a single CLI upgrade. The fixture independently verifies user values, the rendered ConfigMap, and Helm history after native rollback. Tests include refused approval, archive substitution, changed historical values, and a real fetch→deployment task→administrator approval→write checkpoint→revision and digest handoff. A status of `deployed` is not evidence that a business workload is healthy.

## Why the old three coordinates are insufficient

1. The test applies archive A of `rt-chart:1.1.0`, obtains native revision 2, and records the digest of the exact archive and the Kubernetes UID of revision 2's Helm storage record.
2. An unchanged check with this receipt performs no upgrade. A built-out queue test persists its receipt with the observation and checks it after reopening the database. The released `chart_version`, `chart_digest`, `chart_revision` projection is preserved too.
3. In the same test namespace, it uninstalls **only** the fixture release, then installs and upgrades a new release with the same name to revision 2. Archive B has the same chart version but different bytes and a different declared ConfigMap. Its revision record has a different UID.
4. The runner replays the new installation's actual status/metadata against the old binding in the released 1.1.19 adapter (offline; no Helm writes). The original skip predicate reports `no change`. The Go adapter refuses to treat A's digest as installed evidence for B.

For a 1.1.19 receipt with matching version/revision/digest but no native record UID, an automatic check is neither a no-op nor permission to run Helm hooks. Live administrators can `POST /api/tasks/:id/helm-takeover/preview`, inspect the selected namespace, release, archive version and SHA-256, then post its `review_fingerprint` to `/confirm`. Confirmation records additional consent on the latest deployment plan; it does not run Helm, replace approval or change the legacy receipt. Both calls read the release from the stored binding, never from request parameters. The worker must recheck the current UID, values, manifest, connection, plan and selected package when recording the write marker. If evidence changed, preview again. After the verified submission, a restarted process uses the new receipt rather than reapplying. These routes do not belong on the frozen preview server; no production consumer is enabled by this fixture.


## Live admission evidence

`ReadAdmission` captures revision-pinned values and declared manifests, the native Helm record UID, and metadata-only Deployment/StatefulSet/DaemonSet ownership markers in the bound namespace. Pagination, authorization failures and changed release identity must not produce partial evidence. Kubernetes may encode an empty metadata list as `items: null`; an absent `items` field is rejected. The fixture grants only get/list permission for these workload types and does not create business Pods.

A matching persisted receipt can establish the current chart digest. A legacy receipt without its original record UID cannot; its digest remains unknown even when chart version and revision match. Configuration hashes intentionally describe chart version and values, not archive identity. The protected runtime state and review evidence bind the digest and native record identity separately. Values and manifests never appear in the public diff.

The live fixture exercises this reader before and after an upgrade, including the legacy-receipt case, then reruns upgrade, rollback, reinstall and explicit takeover acceptance.

The queue fixture now uses `ReviewHelmDeploymentTask`: it loads the task's current binding, selected chart, connection and installed receipt together, reads the live release outside the transaction, and checks the stored inputs again. Manual and automatic tests reject changed bindings, sources, connections, receipts, payloads and cancelled tasks; failed reads discard partial evidence. A missing optional index digest stays unknown rather than preventing a read-only preview. This does not authorize an unverified archive write.

For a new version and a same-name reinstallation, the real fixture stages the live evidence, refreshes and approves it through administrator HTTP routes, then rereads evidence at the write checkpoint. Stale review fingerprints fail, repeated approval does not start an attempt, and takeover still requires its separate package confirmation. Reopening the database retains the native receipt and does not replay the upgrade. The ConfigMap-only fixture verifies Helm submission, not application health or the full frontend management workflow.


## Index entries without a digest

Four isolated 1.1.19 CLI cases establish the optional-digest behavior: an absent or empty index digest skips an unchanged chart version, while a new version records the SHA-256 of the downloaded archive. The Go live queue fixture also runs with an index that omits the digest. Before mutation, its checkpoint must persist `submitted_chart_digest` for the verified archive; a missing commitment leaves `mutation_started` false. The submission receipt must match that commitment and the selected chart version. Invalid index digests, conflicting commitments and substituted receipts are rejected. Reopening the database retains the receipt and observation without another upgrade.

This case verifies a new-version submission on the dedicated ConfigMap-only release. It does not establish business workload readiness or the complete frontend workflow.
