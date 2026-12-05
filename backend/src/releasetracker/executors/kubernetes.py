from __future__ import annotations

from contextlib import contextmanager
from dataclasses import dataclass
from datetime import date, datetime
from typing import Any
import hashlib
import importlib
import json
import logging
import os
import re
import subprocess
import tempfile

from ..services.runtime_policy import runtime_operation_policy
from ..services.deployment_plan import MANAGED_MARKERS
from . import kubernetes_artifact_evidence, kubernetes_recovery
from .base import (
    BaseRuntimeAdapter,
    RuntimeMutationError,
    RuntimeTarget,
    RuntimeUpdateResult,
    offload_blocking_runtime_adapter_methods,
)

logger = logging.getLogger(__name__)


@dataclass(frozen=True)
class HelmReleaseFacts:
    """Deployed Helm facts, read from the command that actually reports each one."""

    chart_name: str | None = None
    chart_version: str | None = None
    app_version: str | None = None
    revision: int | None = None
    status: str | None = None


def _text(value: Any) -> str | None:
    return value.strip() if isinstance(value, str) and value.strip() else None


def _json_object(output: str, label: str) -> dict[str, Any]:
    try:
        value = json.loads(output) if output.strip() else {}
    except json.JSONDecodeError as exc:
        raise ValueError(f"{label} is not valid JSON") from exc
    if not isinstance(value, dict):
        raise ValueError(f"{label} must be an object")
    return value


def _split_chart_reference(
    value: str | None, expected_name: str | None = None
) -> tuple[str | None, str | None]:
    """Accept one unambiguous chart-name/SemVer split, including prerelease suffixes."""
    if not value:
        return None, None
    number = r"(?:0|[1-9][0-9]*)"
    identifier = rf"(?:{number}|[0-9]*[A-Za-z-][0-9A-Za-z-]*)"
    version = rf"v?{number}\.{number}\.{number}(?:-{identifier}(?:\.{identifier})*)?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?"
    matches = [
        (value[:index], value[index + 1 :])
        for index, char in enumerate(value)
        if char == "-"
        and re.fullmatch(r"[a-z0-9][a-z0-9._-]*", value[:index])
        and (expected_name is None or value[:index] == expected_name)
        and re.fullmatch(version, value[index + 1 :])
    ]
    return matches[0] if len(matches) == 1 else (None, None)


@offload_blocking_runtime_adapter_methods
class KubernetesRuntimeAdapter(BaseRuntimeAdapter):
    def __init__(self, runtime_connection, apps_api=None):
        super().__init__(runtime_connection)
        self._apps_api = apps_api
        self._core_api = None

    def supports_single_image_operations(self, target_ref: dict[str, Any]) -> bool:
        """Workloads and Helm releases are grouped targets, never single images."""
        del target_ref
        return False

    async def discover_targets(self, namespace: str | None = None) -> list[RuntimeTarget]:
        apps_api = self._get_apps_api()
        targets: list[RuntimeTarget] = []

        for discovery_namespace in self._resolve_discovery_namespaces(namespace):
            workloads = self._list_workloads(apps_api, discovery_namespace)
            helm_release_workloads = self._group_helm_release_workloads(
                workloads, discovery_namespace
            )
            for release_key in sorted(helm_release_workloads):
                release_workloads = helm_release_workloads[release_key]
                targets.append(
                    self._build_helm_release_target(discovery_namespace, release_workloads)
                )

            for workload in workloads:
                if self._get_helm_release_name(workload):
                    continue
                containers = self._workload_containers(workload)
                if not containers:
                    continue
                services = [
                    {"service": container["name"], "image": container["image"]}
                    for container in containers
                ]
                target_ref = {
                    "mode": "kubernetes_workload",
                    "namespace": discovery_namespace,
                    "kind": workload["kind"],
                    "name": workload["name"],
                    "services": services,
                    "service_count": len(services),
                }
                targets.append(
                    RuntimeTarget(
                        runtime_type="kubernetes",
                        name=f"{workload['kind'].lower()}/{workload['name']}",
                        target_ref=target_ref,
                        image=services[0]["image"] if len(services) == 1 else None,
                    )
                )
        return targets

    async def discover_namespaces(self) -> list[str]:
        core_api = self._get_core_api()
        namespaces = [
            item.metadata.name
            for item in core_api.list_namespace().items
            if getattr(item.metadata, "name", None)
        ]
        return sorted(set(namespaces))

    async def validate_target_ref(self, target_ref: dict[str, Any]) -> None:
        if target_ref.get("mode") == "helm_release":
            self._get_helm_release(target_ref)
            return

        self._require_workload_target_mode(target_ref)
        namespace = self._require_target_field(target_ref, "namespace")
        self._authorize_namespace(namespace)
        kind = self._require_target_field(target_ref, "kind")
        name = self._require_target_field(target_ref, "name")
        self._validate_workload_kind(kind)
        self._get_workload(kind, name, namespace)

    async def get_managed_markers(self, target_ref: dict[str, Any]) -> tuple[dict[str, str], ...]:
        if target_ref.get("mode") == "helm_release":
            self._get_helm_release(target_ref)
            namespace = self._require_target_field(target_ref, "namespace")
            release_name = self._require_target_field(target_ref, "release_name")
            candidates = []
            for workload in self._list_workloads(self._get_apps_api(), namespace):
                labels = workload.get("labels") or {}
                annotations = workload.get("annotations") or {}
                if (
                    annotations.get("meta.helm.sh/release-name") == release_name
                    or labels.get("app.kubernetes.io/instance") == release_name
                ):
                    candidates.append({"labels": labels, "annotations": annotations})
        else:
            namespace = self._require_target_field(target_ref, "namespace")
            kind = self._require_target_field(target_ref, "kind")
            name = self._require_target_field(target_ref, "name")
            workload = self._get_workload(kind, name, namespace)
            metadata = workload.get("metadata") if isinstance(workload, dict) else None
            spec = workload.get("spec") if isinstance(workload, dict) else None
            template = spec.get("template") if isinstance(spec, dict) else None
            template_metadata = template.get("metadata") if isinstance(template, dict) else None
            candidates = [metadata, template_metadata]

        def marker_set(candidate) -> dict[str, str]:
            markers: dict[str, str] = {}
            if not isinstance(candidate, dict):
                return markers
            for field in ("annotations", "labels"):
                values = candidate.get(field)
                if isinstance(values, dict):
                    markers.update(
                        {
                            key: value
                            for key, value in values.items()
                            if isinstance(key, str) and isinstance(value, str)
                        }
                    )
            return markers

        if target_ref.get("mode") == "helm_release":
            return tuple(marker_set(candidate) for candidate in candidates) or ({},)
        return (marker_set(candidates[0]) | marker_set(candidates[1]),)

    async def get_current_image(self, target_ref: dict[str, Any]) -> str:
        self._require_workload_target_mode(target_ref)
        raise ValueError(
            "Kubernetes workload targets use service_bindings, not single-container image reads"
        )

    async def capture_snapshot(
        self, target_ref: dict[str, Any], current_image: str
    ) -> dict[str, Any]:
        del current_image
        if target_ref.get("mode") == "helm_release":
            return await self.capture_helm_release_snapshot(target_ref)
        self._require_workload_target_mode(target_ref)
        namespace = self._require_target_field(target_ref, "namespace")
        kind = self._require_target_field(target_ref, "kind")
        name = self._require_target_field(target_ref, "name")
        self._authorize_namespace(namespace)
        self._validate_workload_kind(kind)
        workload = self._get_workload(kind, name, namespace)
        containers = {
            container["name"]: container["image"]
            for container in self._workload_containers(workload)
        }
        if not containers:
            raise ValueError("Kubernetes workload snapshot has no container images")
        snapshot = {
            "mode": "kubernetes_workload",
            "runtime_type": "kubernetes",
            "namespace": namespace,
            "kind": kind,
            "name": name,
            "workload": workload,
            "containers": containers,
            "recovery_scope": (
                "workload_spec" if workload.get("api_spec") is not None else "container_images"
            ),
            "recovery_exclusions": [
                "workload_metadata",
                "server_metadata",
                "referenced_resources",
                "volume_data",
            ],
        }
        snapshot["artifact_evidence"] = kubernetes_artifact_evidence.collect(self, snapshot)
        return snapshot

    async def validate_snapshot(self, target_ref: dict[str, Any], snapshot: dict[str, Any]) -> None:
        if not isinstance(snapshot, dict) or not snapshot:
            raise ValueError("snapshot must be a non-empty dict")
        if target_ref.get("mode") == "helm_release":
            await self.validate_helm_release_snapshot(target_ref, snapshot)
            return
        if target_ref.get("mode") == "kubernetes_workload":
            if snapshot.get("mode") != "kubernetes_workload":
                raise ValueError("snapshot.mode must be kubernetes_workload")
            for field in ("namespace", "kind", "name"):
                value = snapshot.get(field)
                if not isinstance(value, str) or not value.strip():
                    raise ValueError(f"snapshot.{field} must be a non-empty string")
                if value != target_ref.get(field):
                    raise ValueError(f"snapshot.{field} must match target_ref.{field}")
            workload = snapshot.get("workload")
            containers = snapshot.get("containers")
            if not isinstance(workload, dict) or not workload:
                raise ValueError("snapshot.workload must be a non-empty dict")
            if not isinstance(containers, dict) or not containers:
                raise ValueError("snapshot.containers must be a non-empty dict")
            for service, image in containers.items():
                if not isinstance(service, str) or not service.strip():
                    raise ValueError("snapshot.containers contains an invalid service")
                if not isinstance(image, str) or not image.strip():
                    raise ValueError(f"snapshot.containers.{service} must be a non-empty string")
            return
        for field in ("namespace", "kind", "name", "container", "image"):
            value = snapshot.get(field)
            if not isinstance(value, str) or not value.strip():
                raise ValueError(f"snapshot.{field} must be a non-empty string")
        workload = snapshot.get("workload")
        if not isinstance(workload, dict) or not workload:
            raise ValueError("snapshot.workload must be a non-empty dict")

    async def update_image(self, target_ref: dict[str, Any], new_image: str) -> RuntimeUpdateResult:
        self._require_workload_target_mode(target_ref)
        raise ValueError("Kubernetes workload targets use grouped service updates")

    async def fetch_workload_service_images(
        self, target_ref: dict[str, Any]
    ) -> dict[str, str | None]:
        self._require_workload_target_mode(target_ref)
        namespace = self._require_target_field(target_ref, "namespace")
        self._authorize_namespace(namespace)
        kind = self._require_target_field(target_ref, "kind")
        name = self._require_target_field(target_ref, "name")
        self._validate_workload_kind(kind)
        workload = self._get_workload(kind, name, namespace)
        return {
            container["name"]: container["image"]
            for container in self._workload_containers(workload)
        }

    async def update_workload_services(
        self,
        target_ref: dict[str, Any],
        service_target_images: dict[str, str],
    ) -> RuntimeUpdateResult:
        self._require_workload_target_mode(target_ref)
        namespace = self._require_target_field(target_ref, "namespace")
        self._authorize_namespace(namespace)
        kind = self._require_target_field(target_ref, "kind")
        name = self._require_target_field(target_ref, "name")
        self._validate_workload_kind(kind)

        if not service_target_images:
            return RuntimeUpdateResult(
                updated=False,
                old_image=None,
                new_image=None,
                message="runtime already at target image",
            )

        current_images = await self.fetch_workload_service_images(target_ref)
        missing_services = sorted(
            service for service in service_target_images if service not in current_images
        )
        if missing_services:
            raise ValueError(
                "Kubernetes workload does not contain selected container(s): "
                + ", ".join(missing_services)
            )

        from ..services.deployment_version_evidence import force_image_update

        containers_patch = [
            {
                "name": service,
                "image": image,
                **(
                    {"imagePullPolicy": "Always"}
                    if image == current_images[service]
                    and "@" not in image
                    and force_image_update(service)
                    else {}
                ),
            }
            for service, image in sorted(service_target_images.items())
        ]
        template_patch = {"spec": {"containers": containers_patch}}
        markers = MANAGED_MARKERS.get()
        if markers:
            template_patch["metadata"] = {"annotations": markers}
        patch_body = {"spec": {"template": template_patch}}
        from ..services.deployment_diff import verify_update_state

        live = await verify_update_state(self, target_ref)
        forced = [c["name"] for c in containers_patch if "imagePullPolicy" in c]
        if forced:
            from ..services.workload_pull_policy import check_pull_override

            if live is None:
                live = {"workload": self._get_workload(kind, name, namespace)}
                live_images = {c["name"]: c["image"] for c in self._workload_containers(live["workload"])}
                if any(live_images.get(s) != current_images[s] for s in forced):
                    raise ValueError("deployment_configuration_changed")
            for service in forced:
                check_pull_override(target_ref, live["workload"], service)
        if live is not None:
            metadata = live["workload"].get("metadata") or {}
            resource_version = metadata.get("resourceVersion") or metadata.get("resource_version")
            if not resource_version or not metadata.get("uid"):
                raise ValueError("deployment_concurrency_identity_unavailable")
            patch_body["metadata"] = {
                "resourceVersion": str(resource_version),
                "uid": metadata["uid"],
            }

        apps_api = self._get_apps_api()
        from ..services.task_effects import mark_deployment_mutation

        await mark_deployment_mutation()
        if kind == "Deployment":
            submitted = apps_api.patch_namespaced_deployment(name, namespace, patch_body)
        elif kind == "StatefulSet":
            submitted = apps_api.patch_namespaced_stateful_set(name, namespace, patch_body)
        elif kind == "DaemonSet":
            submitted = apps_api.patch_namespaced_daemon_set(name, namespace, patch_body)
        else:
            raise ValueError("Unsupported Kubernetes workload kind")

        # Preserve the API response identity, not a later GET that may observe an
        # external writer. The durable handoff consumes this before releasing ownership.
        submitted_spec = self._readiness_fields(getattr(submitted, "spec", None))
        template = submitted_spec.get("template") or {}
        self._readiness_submission = {
            "template_fingerprint": (
                hashlib.sha256(
                    json.dumps(template, sort_keys=True, separators=(",", ":")).encode()
                ).hexdigest()
                if template
                else None
            ),
            "namespace": namespace,
            "kind": kind,
            "name": name,
            "metadata": self._readiness_fields(getattr(submitted, "metadata", None)),
            "images": dict(service_target_images),
        }
        return RuntimeUpdateResult(
            updated=True,
            old_image=None,
            new_image=None,
            message=(
                "Kubernetes workload updated for containers: "
                + ", ".join(sorted(service_target_images))
            ),
        )

    async def get_helm_release_version(self, target_ref: dict[str, Any]) -> str | None:
        facts = self._helm_release_facts(target_ref)
        return facts.chart_version

    async def get_helm_release_digest(self, target_ref: dict[str, Any]) -> str | None:
        from ..services.deployment_baseline import chart_digest

        facts = self._helm_release_facts(target_ref)
        if (
            facts.revision
            and facts.revision == target_ref.get("chart_revision")
            and facts.chart_version == target_ref.get("chart_version")
        ):
            return chart_digest(target_ref.get("chart_digest"))
        return None

    def _helm_release_facts(
        self,
        target_ref: dict[str, Any],
        *,
        release: dict[str, Any] | None = None,
        lenient: bool = False,
    ) -> HelmReleaseFacts:
        """Read every Helm fact here; each command reports a different shape.

        Helm 3.17 `status -o json` has no chart block, `get metadata` reports the chart
        name, chart version, appVersion and revision, and `list` reports `chart` as
        `name-version`. One reader keeps discovery, snapshots, upgrades and readiness
        consistent instead of letting each call site parse its own shape.
        """
        if release is None:
            release = self._optional_helm_command(
                target_ref, lambda: self._get_helm_release(target_ref), "status", lenient
            )
        revision = self._parse_helm_release_revision(release)
        status = (release.get("info") or {}).get("status")
        metadata = self._optional_helm_command(
            target_ref, lambda: self._helm_release_metadata(target_ref), "metadata", lenient
        )
        if metadata:
            chart_name = _text(metadata.get("chart"))
            chart_version = _text(metadata.get("version"))
            app_version = _text(metadata.get("appVersion"))
            record = metadata
        else:
            record = self._optional_helm_command(
                target_ref, lambda: self._helm_release_list_entry(target_ref), "list", lenient
            )
            chart_name, chart_version = _split_chart_reference(
                _text(record.get("chart")), _text(target_ref.get("chart_name"))
            )
            app_version = _text(record.get("app_version"))
        if not record:
            return HelmReleaseFacts(revision=revision, status=status)
        # Metadata's version is a chart version; only its revision identifies a release write.
        record_revision = self._parse_helm_release_revision({"revision": record.get("revision")})
        record_status = _text(record.get("status"))
        if (
            record_revision is None
            or (revision is not None and revision != record_revision)
            or (record.get("name") is not None and record["name"] != target_ref.get("release_name"))
            or (
                record.get("namespace") is not None
                and record["namespace"] != target_ref.get("namespace")
            )
            or (status and record_status and status != record_status)
            or (target_ref.get("chart_name") and chart_name != target_ref["chart_name"])
        ):
            if lenient:
                return HelmReleaseFacts()
            raise ValueError(
                "Helm release metadata changed or does not match target; retry the read"
            )
        return HelmReleaseFacts(
            chart_name=chart_name,
            chart_version=chart_version,
            app_version=app_version,
            revision=record_revision,
            status=record_status or status,
        )

    def _optional_helm_command(self, target_ref, read, command, lenient):
        try:
            return read()
        except Exception as exc:
            if not lenient:
                raise
            self._log_optional_helm_metadata_failure(
                command,
                str(target_ref.get("namespace")),
                str(target_ref.get("release_name")),
                exc,
            )
            return {}

    def _helm_release_metadata(self, target_ref: dict[str, Any]) -> dict[str, Any]:
        self._require_helm_release_target_mode(target_ref)
        namespace = self._require_target_field(target_ref, "namespace")
        self._authorize_namespace(namespace)
        release_name = self._require_target_field(target_ref, "release_name")
        return _json_object(
            self._run_helm_command(
                ["get", "metadata", release_name, "--namespace", namespace, "--output", "json"]
            ),
            "Helm release metadata",
        )

    def _helm_release_list_entry(self, target_ref: dict[str, Any]) -> dict[str, Any]:
        self._require_helm_release_target_mode(target_ref)
        namespace = self._require_target_field(target_ref, "namespace")
        self._authorize_namespace(namespace)
        release_name = self._require_target_field(target_ref, "release_name")
        output = self._run_helm_command(
            [
                "list",
                "--all",
                "--namespace",
                namespace,
                "--filter",
                f"^{re.escape(release_name)}$",
                "--output",
                "json",
            ]
        )
        try:
            releases = json.loads(output) if output.strip() else []
        except json.JSONDecodeError as exc:
            raise ValueError("Helm release list is not valid JSON") from exc
        if not isinstance(releases, list):
            raise ValueError("Helm release list must be a list")
        for item in releases:
            if isinstance(item, dict) and item.get("name") == release_name:
                return item
        return {}

    async def capture_helm_release_snapshot(self, target_ref: dict[str, Any]) -> dict[str, Any]:
        release = self._get_helm_release(target_ref)
        facts = self._helm_release_facts(target_ref, release=release)
        if not facts.chart_name or not facts.chart_version or facts.revision is None:
            raise ValueError("Live Helm chart metadata is unavailable; cannot capture a snapshot")
        namespace = self._require_target_field(target_ref, "namespace")
        release_name = self._require_target_field(target_ref, "release_name")
        # Pin both documents to one revision; reject a concurrent release change.
        values_output = self._run_helm_command(
            [
                "get",
                "values",
                release_name,
                "--namespace",
                namespace,
                "--revision",
                str(facts.revision),
                "--output",
                "json",
            ]
        )
        try:
            values = json.loads(values_output)
        except (ValueError, TypeError):
            raise ValueError("Helm user values are not valid JSON") from None
        if values is None:
            values = {}
        manifest = self._run_helm_command(
            [
                "get",
                "manifest",
                release_name,
                "--namespace",
                namespace,
                "--revision",
                str(facts.revision),
            ]
        )
        configuration = {"schema": 1, "values": values, "manifest": manifest}
        from ..services.helm_configuration import projection

        projection({"helm_configuration": configuration}, required=True)
        current = self._helm_release_facts(target_ref)
        if (current.chart_name, current.chart_version, current.revision, current.status) != (
            facts.chart_name,
            facts.chart_version,
            facts.revision,
            facts.status,
        ):
            raise ValueError("Helm release changed while collecting configuration")
        snapshot = {
            "mode": "helm_release",
            "namespace": namespace,
            "release_name": release_name,
            "chart_name": facts.chart_name or self._optional_target_field(target_ref, "chart_name"),
            "chart_version": facts.chart_version,
            "app_version": facts.app_version
            or self._optional_target_field(target_ref, "app_version"),
            "release": release,
            "helm_configuration": configuration,
        }
        if facts.revision is not None:
            snapshot["revision"] = facts.revision
        return snapshot

    async def validate_helm_release_snapshot(
        self, target_ref: dict[str, Any], snapshot: dict[str, Any]
    ) -> None:
        if not isinstance(snapshot, dict) or not snapshot:
            raise ValueError("snapshot must be a non-empty dict")
        if snapshot.get("mode") != "helm_release":
            raise ValueError("snapshot.mode must be helm_release")
        for field in ("namespace", "release_name", "chart_version"):
            value = snapshot.get(field)
            if not isinstance(value, str) or not value.strip():
                raise ValueError(f"snapshot.{field} must be a non-empty string")
        if snapshot.get("namespace") != self._require_target_field(target_ref, "namespace"):
            raise ValueError("snapshot.namespace must match target_ref.namespace")
        if snapshot.get("release_name") != self._require_target_field(target_ref, "release_name"):
            raise ValueError("snapshot.release_name must match target_ref.release_name")
        release = snapshot.get("release")
        if not isinstance(release, dict) or not release:
            raise ValueError("snapshot.release must be a non-empty dict")
        revision = snapshot.get("revision")
        if revision is not None and (
            isinstance(revision, bool) or not isinstance(revision, int) or revision < 1
        ):
            raise ValueError("snapshot.revision must be a positive integer")

    def _ensure_helm_marker_target(self, target_ref: dict[str, Any]) -> None:
        if not MANAGED_MARKERS.get():
            return
        namespace = self._require_target_field(target_ref, "namespace")
        release_name = self._require_target_field(target_ref, "release_name")
        apps_api = self._get_apps_api()
        supported = {"Deployment", "StatefulSet", "DaemonSet"}
        matched = [
            workload
            for workload in self._list_workloads(apps_api, namespace)
            if (
                (workload.get("annotations") or {}).get("meta.helm.sh/release-name") == release_name
                or (workload.get("labels") or {}).get("app.kubernetes.io/instance") == release_name
            )
        ]
        if not any(workload.get("kind") in supported for workload in matched):
            raise RuntimeError(
                "Helm release has no identifiable workload to receive ReleaseTracker markers"
            )
        for workload in matched:
            if workload.get("kind") in supported and not hasattr(
                apps_api,
                {
                    "Deployment": "patch_namespaced_deployment",
                    "StatefulSet": "patch_namespaced_stateful_set",
                    "DaemonSet": "patch_namespaced_daemon_set",
                }[workload["kind"]],
            ):
                raise RuntimeError(
                    f"Kubernetes API cannot mark Helm {workload.get('kind')} resources"
                )

    def _apply_helm_managed_markers(self, target_ref: dict[str, Any]) -> None:
        markers = MANAGED_MARKERS.get()
        if not markers:
            return
        namespace = self._require_target_field(target_ref, "namespace")
        release_name = self._require_target_field(target_ref, "release_name")
        apps_api = self._get_apps_api()
        patch_methods = {
            "Deployment": "patch_namespaced_deployment",
            "StatefulSet": "patch_namespaced_stateful_set",
            "DaemonSet": "patch_namespaced_daemon_set",
        }
        matched = 0
        for workload in self._list_workloads(apps_api, namespace):
            labels = workload.get("labels") or {}
            annotations = workload.get("annotations") or {}
            if not (
                annotations.get("meta.helm.sh/release-name") == release_name
                or labels.get("app.kubernetes.io/instance") == release_name
            ):
                continue
            method_name = patch_methods.get(workload.get("kind"))
            name = workload.get("name")
            if method_name is None or not isinstance(name, str) or not name.strip():
                continue
            method = getattr(apps_api, method_name, None)
            if method is None:
                raise RuntimeError(
                    f"Kubernetes API cannot mark Helm {workload.get('kind')} resources"
                )
            method(name=name, namespace=namespace, body={"metadata": {"annotations": markers}})
            matched += 1
        if matched == 0:
            raise RuntimeError(
                "Helm release has no identifiable workload to receive ReleaseTracker markers"
            )

    async def upgrade_helm_release(
        self,
        target_ref: dict[str, Any],
        *,
        chart_ref: str,
        chart_version: str,
        repo_url: str | None,
        expected_digest: str | None = None,
    ) -> RuntimeUpdateResult:
        from pathlib import Path
        from ..services.deployment_baseline import chart_digest
        from ..services.deployment_diff import verify_update_state
        from ..services.task_effects import mark_deployment_mutation

        namespace = self._require_target_field(target_ref, "namespace")
        release_name = self._require_target_field(target_ref, "release_name")
        self._authorize_namespace(namespace)
        if not isinstance(chart_ref, str) or not chart_ref.strip():
            raise ValueError("chart_ref must be a non-empty string")
        if not isinstance(chart_version, str) or not chart_version.strip():
            raise ValueError("chart_version must be a non-empty string")
        expected = chart_digest(expected_digest)
        if expected_digest and expected is None:
            raise ValueError("Invalid expected chart SHA256 digest")
        if expected and chart_ref.startswith("oci://"):
            raise ValueError("OCI manifest digests cannot verify a chart archive")
        current_version = await self.get_helm_release_version(target_ref)
        if current_version == chart_version and (
            not expected or await self.get_helm_release_digest(target_ref) == expected
        ):
            return RuntimeUpdateResult(
                False,
                current_version,
                chart_version,
                "Helm release already at target chart artifact",
            )

        # Upgrade the exact downloaded archive, so index changes cannot replace an approved artifact.
        with tempfile.TemporaryDirectory(prefix="releasetracker-chart-") as directory:
            pull = [
                "pull",
                chart_ref.strip(),
                "--version",
                chart_version.strip(),
                "--destination",
                directory,
            ]
            if isinstance(repo_url, str) and repo_url.strip():
                pull.extend(["--repo", repo_url.strip()])
            self._run_helm_command(pull)
            archives = list(Path(directory).glob("*.tgz"))
            if len(archives) != 1 or archives[0].is_symlink():
                raise ValueError("Helm pull did not produce one chart archive")
            with archives[0].open("rb") as archive:
                actual_digest = "sha256:" + hashlib.file_digest(archive, "sha256").hexdigest()
            if expected and actual_digest != expected:
                raise ValueError("Downloaded chart digest does not match approved target")
            self._ensure_helm_marker_target(target_ref)
            await verify_update_state(self, target_ref)
            await mark_deployment_mutation()
            try:
                receipt = json.loads(
                    self._run_helm_command(
                        [
                            "upgrade",
                            release_name,
                            str(archives[0]),
                            "--namespace",
                            namespace,
                            "--install",
                            "--reuse-values",
                            "--output",
                            "json",
                        ]
                    )
                )
                revision = self._parse_helm_release_revision(receipt)
                if (
                    not revision
                    or receipt.get("name") != release_name
                    or receipt.get("namespace") != namespace
                ):
                    raise ValueError("Helm upgrade receipt does not match target")
                installed = self._helm_release_facts(target_ref)
                if installed.chart_version != chart_version or installed.revision != revision:
                    raise ValueError("Helm installed release does not match upgrade receipt")
                self._apply_helm_managed_markers(target_ref)
            except Exception as exc:
                raise RuntimeMutationError(str(exc), destructive_started=True) from exc
        return RuntimeUpdateResult(
            True,
            current_version,
            chart_version,
            f"Helm release upgraded to chart version {chart_version}",
            artifact_digest=actual_digest,
            artifact_revision=revision,
        )

    async def recover_helm_release_from_snapshot(
        self, target_ref: dict[str, Any], snapshot: dict[str, Any]
    ) -> RuntimeUpdateResult:
        await self.validate_helm_release_snapshot(target_ref, snapshot)
        namespace = self._require_target_field(target_ref, "namespace")
        release_name = self._require_target_field(target_ref, "release_name")
        chart_name = snapshot.get("chart_name")
        chart_version = snapshot.get("chart_version")
        if not isinstance(chart_name, str) or not chart_name.strip():
            raise ValueError("snapshot.chart_name must be a non-empty string")
        if not isinstance(chart_version, str) or not chart_version.strip():
            raise ValueError("snapshot.chart_version must be a non-empty string")
        revision = snapshot.get("revision")
        if isinstance(revision, int) and not isinstance(revision, bool) and revision > 0:
            self._run_helm_command(
                [
                    "rollback",
                    release_name,
                    str(revision),
                    "--namespace",
                    namespace,
                ]
            )
        else:
            self._run_helm_command(
                [
                    "upgrade",
                    release_name,
                    chart_name,
                    "--namespace",
                    namespace,
                    "--version",
                    chart_version,
                    "--install",
                    "--reuse-values",
                ]
            )
        self._apply_helm_managed_markers(target_ref)
        return RuntimeUpdateResult(
            updated=True,
            old_image=None,
            new_image=chart_version,
            message="Helm release recovered from snapshot",
        )

    async def recover_workload_from_snapshot(
        self, target_ref: dict[str, Any], snapshot: dict[str, Any]
    ) -> RuntimeUpdateResult:
        await self.validate_snapshot(target_ref, snapshot)
        namespace = self._require_target_field(target_ref, "namespace")
        kind = self._require_target_field(target_ref, "kind")
        name = self._require_target_field(target_ref, "name")
        self._authorize_namespace(namespace)
        self._validate_workload_kind(kind)
        if snapshot.get("runtime_type") != "kubernetes":
            raise ValueError("snapshot runtime_type must be kubernetes")
        snapshot = kubernetes_artifact_evidence.prepare(snapshot)
        current = self._get_workload(kind, name, namespace)
        current_containers = {
            container["name"]: container["image"]
            for container in self._workload_containers(current)
        }
        previous_containers = snapshot["containers"]
        missing = sorted(set(previous_containers) - set(current_containers))
        if missing and snapshot.get("recovery_scope") != "workload_spec":
            raise ValueError(
                "Kubernetes workload recovery containers are missing: " + ", ".join(missing)
            )
        metadata = current.get("metadata")
        resource_version = None
        if isinstance(metadata, dict):
            resource_version = metadata.get("resourceVersion") or metadata.get("resource_version")
        if not isinstance(resource_version, str) or not resource_version.strip():
            raise ValueError("Kubernetes workload recovery requires resourceVersion")
        saved_metadata = snapshot["workload"].get("metadata") or {}
        saved_uid = saved_metadata.get("uid")
        current_uid = metadata.get("uid")
        if not isinstance(saved_uid, str) or not saved_uid.strip():
            raise ValueError("Kubernetes workload recovery requires snapshot UID")
        if current_uid != saved_uid:
            raise ValueError("Kubernetes workload UID changed since snapshot capture")
        kubernetes_recovery.validate_images(previous_containers)
        kubernetes_recovery.validate_strategy(current)
        expected_spec = kubernetes_recovery.recovery_spec(snapshot, current)
        patch_body = {
            "metadata": {"uid": saved_uid, "resourceVersion": resource_version},
            "spec": {
                "template": {
                    "spec": {
                        "containers": [
                            {"name": service, "image": image}
                            for service, image in sorted(previous_containers.items())
                        ]
                    }
                }
            },
        }
        if expected_spec is not None:
            patch_body = [
                {"op": "test", "path": "/metadata/uid", "value": saved_uid},
                {"op": "test", "path": "/metadata/resourceVersion", "value": resource_version},
                {"op": "replace", "path": "/spec", "value": expected_spec},
            ]
        apps_api = self._get_apps_api()
        if kind == "Deployment":
            submitted = apps_api.patch_namespaced_deployment(name, namespace, patch_body)
        elif kind == "StatefulSet":
            submitted = apps_api.patch_namespaced_stateful_set(name, namespace, patch_body)
        elif kind == "DaemonSet":
            submitted = apps_api.patch_namespaced_daemon_set(name, namespace, patch_body)
        else:  # pragma: no cover - guarded by validate_snapshot
            raise ValueError("Unsupported Kubernetes workload kind")
        await kubernetes_recovery.verify_rollout(
            self, target_ref, submitted, previous_containers, current, expected_spec
        )
        return RuntimeUpdateResult(
            updated=True,
            old_image="; ".join(
                f"{service}={current_containers.get(service, '')}"
                for service in sorted(previous_containers)
            ),
            new_image="; ".join(
                f"{service}={image}" for service, image in sorted(previous_containers.items())
            ),
            message=(
                "Kubernetes workload spec restored and rollout verified"
                if expected_spec is not None
                else "Kubernetes workload images restored and rollout verified"
            ),
        )

    async def recover_from_snapshot(
        self, target_ref: dict[str, Any], snapshot: dict[str, Any]
    ) -> RuntimeUpdateResult:
        if target_ref.get("mode") == "helm_release":
            return await self.recover_helm_release_from_snapshot(target_ref, snapshot)
        if target_ref.get("mode") == "kubernetes_workload":
            return await self.recover_workload_from_snapshot(target_ref, snapshot)
        return await super().recover_from_snapshot(target_ref, snapshot)

    async def probe_runtime_native_health(
        self,
        target_ref: dict[str, Any],
        *,
        baseline: dict[str, Any],
        services: list[str] | None = None,
    ):
        """Kubernetes workload rollout-completion probe.

        Healthy iff:
        - ``status.observedGeneration >= metadata.generation`` recorded at
          the end of the image update.
        - Workload-specific rollout completion condition has fired.
        - Ready replicas match desired replicas.

        ``services`` scopes the probe to a subset of containers for
        grouped workloads (future use; the check runs at the workload
        level only).
        """
        from .health_check.types import ProbeAttemptResult  # noqa: WPS433

        del services  # Evaluated at the workload level only.

        mode = target_ref.get("mode")
        if mode not in {"kubernetes_workload", "helm_release"}:
            return ProbeAttemptResult(
                healthy=False,
                error_category="runtime_api_error",
                last_error=f"unsupported target mode for runtime_native: {mode!r}",
            )

        if mode == "helm_release":
            # Helm release readiness is delegated to HelmStatusProbe via
            # the strategy catalog; the runtime_native strategy is a thin
            # pass-through that expects the runner to have picked the
            # right probe. Anything reaching here is a wiring error.
            return ProbeAttemptResult(
                healthy=False,
                error_category="runtime_api_error",
                last_error=(
                    "helm_release runtime_native probing is only available via "
                    "HelmStatusProbe + workload probes"
                ),
            )

        namespace = target_ref.get("namespace")
        kind = target_ref.get("kind")
        name = target_ref.get("name")
        if not (isinstance(namespace, str) and isinstance(kind, str) and isinstance(name, str)):
            return ProbeAttemptResult(
                healthy=False,
                error_category="runtime_api_error",
                last_error="target_ref missing namespace/kind/name",
            )

        try:
            workload = self._get_workload(kind, name, namespace)
        except Exception as exc:
            return ProbeAttemptResult(
                healthy=False,
                error_category="runtime_api_error",
                last_error=f"failed to fetch workload: {exc}",
            )

        metadata = workload.get("metadata") if isinstance(workload, dict) else None
        status = workload.get("status") if isinstance(workload, dict) else None
        spec = workload.get("spec") if isinstance(workload, dict) else None
        if not (isinstance(metadata, dict) and isinstance(status, dict) and isinstance(spec, dict)):
            return ProbeAttemptResult(
                healthy=False,
                error_category="runtime_api_error",
                last_error="workload response is missing metadata/status/spec",
            )

        observed_generation = status.get("observedGeneration") or status.get("observed_generation")
        generation = metadata.get("generation")
        baseline_generation = baseline.get("generation")
        effective_baseline = baseline_generation if baseline_generation is not None else generation

        detail: dict[str, Any] = {
            "kind": kind,
            "observed_generation": observed_generation,
            "generation": generation,
            "baseline_generation": effective_baseline,
        }

        if (
            observed_generation is None
            or effective_baseline is None
            or observed_generation < effective_baseline
        ):
            return ProbeAttemptResult(
                healthy=False,
                error_category="runtime_api_error",
                detail=detail,
                last_error=(
                    f"observed_generation={observed_generation} has not caught up with "
                    f"baseline={effective_baseline}"
                ),
            )

        # Rollout completion per kind. Missing fields treated as "not yet".
        if kind == "Deployment":
            conditions = status.get("conditions")
            rollout_done = False
            if isinstance(conditions, list):
                for condition in conditions:
                    if not isinstance(condition, dict):
                        continue
                    if (
                        condition.get("type") == "Progressing"
                        and condition.get("reason") == "NewReplicaSetAvailable"
                    ):
                        rollout_done = True
                        break
            if not rollout_done:
                return ProbeAttemptResult(
                    healthy=False,
                    error_category="runtime_api_error",
                    detail=detail,
                    last_error="Deployment rollout not yet NewReplicaSetAvailable",
                )
            desired = spec.get("replicas")
            ready = status.get("readyReplicas") or status.get("ready_replicas") or 0
            detail.update({"desired": desired, "ready": ready})
            if desired is None or ready != desired:
                return ProbeAttemptResult(
                    healthy=False,
                    error_category="runtime_api_error",
                    detail=detail,
                    last_error=f"ready_replicas={ready} != desired={desired}",
                )
            return ProbeAttemptResult(healthy=True, detail=detail)

        if kind == "StatefulSet":
            current_revision = status.get("currentRevision") or status.get("current_revision")
            update_revision = status.get("updateRevision") or status.get("update_revision")
            updated_replicas = status.get("updatedReplicas") or status.get("updated_replicas") or 0
            ready_replicas = status.get("readyReplicas") or status.get("ready_replicas") or 0
            desired = spec.get("replicas")
            detail.update(
                {
                    "current_revision": current_revision,
                    "update_revision": update_revision,
                    "updated_replicas": updated_replicas,
                    "ready": ready_replicas,
                    "desired": desired,
                }
            )
            if (
                current_revision != update_revision
                or updated_replicas != desired
                or ready_replicas != desired
            ):
                return ProbeAttemptResult(
                    healthy=False,
                    error_category="runtime_api_error",
                    detail=detail,
                    last_error=(
                        "StatefulSet rollout not complete: "
                        f"current_revision={current_revision!r} update_revision={update_revision!r} "
                        f"updated_replicas={updated_replicas} ready={ready_replicas} desired={desired}"
                    ),
                )
            return ProbeAttemptResult(healthy=True, detail=detail)

        if kind == "DaemonSet":
            updated_scheduled = (
                status.get("updatedNumberScheduled") or status.get("updated_number_scheduled") or 0
            )
            desired_scheduled = (
                status.get("desiredNumberScheduled") or status.get("desired_number_scheduled") or 0
            )
            ready = status.get("numberReady") or status.get("number_ready") or 0
            detail.update(
                {
                    "updated_scheduled": updated_scheduled,
                    "desired_scheduled": desired_scheduled,
                    "ready": ready,
                }
            )
            if (
                updated_scheduled != desired_scheduled
                or ready != desired_scheduled
                or desired_scheduled == 0
            ):
                return ProbeAttemptResult(
                    healthy=False,
                    error_category="runtime_api_error",
                    detail=detail,
                    last_error=(
                        "DaemonSet rollout not complete: "
                        f"updated_scheduled={updated_scheduled} "
                        f"desired_scheduled={desired_scheduled} ready={ready}"
                    ),
                )
            return ProbeAttemptResult(healthy=True, detail=detail)

        return ProbeAttemptResult(
            healthy=False,
            error_category="runtime_api_error",
            detail=detail,
            last_error=f"unsupported workload kind: {kind!r}",
        )

    def _get_apps_api(self):
        if self._apps_api is None:
            self._apps_api = self._create_apps_api()
        return self._apps_api

    def _get_namespaces(self) -> list[str]:
        namespaces = self.runtime_connection.config.get("namespaces")
        if isinstance(namespaces, list):
            normalized = [
                namespace.strip()
                for namespace in namespaces
                if isinstance(namespace, str) and namespace.strip()
            ]
            if normalized:
                return normalized

        namespace = self.runtime_connection.config.get("namespace")
        if isinstance(namespace, str) and namespace.strip():
            return [namespace.strip()]
        return []

    def _resolve_discovery_namespaces(self, namespace: str | None) -> list[str]:
        configured_namespaces = self._get_namespaces()
        requested_namespace = namespace.strip() if isinstance(namespace, str) else ""

        if requested_namespace:
            if requested_namespace not in configured_namespaces:
                raise ValueError("namespace is not configured for this runtime connection")
            return [requested_namespace]

        if len(configured_namespaces) == 1:
            return configured_namespaces

        if not configured_namespaces:
            raise ValueError("no namespace is configured for this runtime connection")

        raise ValueError("namespace is required when multiple namespaces are configured")

    def _authorize_namespace(self, namespace: str) -> None:
        configured_namespaces = self._get_namespaces()
        if not configured_namespaces:
            raise ValueError("no namespace is configured for this runtime connection")
        if namespace not in configured_namespaces:
            raise ValueError("namespace is not configured for this runtime connection")

    @staticmethod
    def _require_workload_target_mode(target_ref: dict[str, Any]) -> None:
        if target_ref.get("mode") != "kubernetes_workload":
            raise ValueError("kubernetes runtime requires target_ref.mode 'kubernetes_workload'")

    @staticmethod
    def _require_helm_release_target_mode(target_ref: dict[str, Any]) -> None:
        if target_ref.get("mode") != "helm_release":
            raise ValueError("kubernetes runtime requires target_ref.mode 'helm_release'")

    @staticmethod
    def _optional_target_field(target_ref: dict[str, Any], field: str) -> str | None:
        value = target_ref.get(field)
        return value.strip() if isinstance(value, str) and value.strip() else None

    @staticmethod
    def _validate_workload_kind(kind: str) -> None:
        if kind not in {"Deployment", "StatefulSet", "DaemonSet"}:
            raise ValueError("target_ref.kind must be Deployment, StatefulSet, or DaemonSet")

    def _get_core_api(self):
        if self._core_api is None:
            self._core_api = self._create_core_api()
        return self._core_api

    def _load_kubernetes_modules(self):
        try:
            client = importlib.import_module("kubernetes.client")
            config = importlib.import_module("kubernetes.config")
        except ImportError as exc:
            raise RuntimeError(
                "Missing Python dependency 'kubernetes' required by KubernetesRuntimeAdapter"
            ) from exc
        return client, config

    def _configure_kubernetes_client(self, config_module) -> None:
        if self.runtime_connection.config.get("in_cluster"):
            config_module.load_incluster_config()
            return

        kubeconfig = self.runtime_connection.secrets.get("kubeconfig")
        context = self.runtime_connection.config.get("context")
        if kubeconfig:
            config_module.load_kube_config_from_dict(
                self._parse_kubeconfig(kubeconfig), context=context
            )
        else:
            config_module.load_kube_config(context=context)

    def _create_apps_api(self):
        client, config = self._load_kubernetes_modules()
        self._configure_kubernetes_client(config)
        return client.AppsV1Api()

    def _create_core_api(self):
        client, config = self._load_kubernetes_modules()
        self._configure_kubernetes_client(config)
        return client.CoreV1Api()

    def _parse_kubeconfig(self, kubeconfig: str) -> dict[str, Any]:
        import yaml

        data = yaml.safe_load(kubeconfig)
        if not isinstance(data, dict):
            raise ValueError("Invalid kubeconfig content")
        return data

    def _get_helm_release(self, target_ref: dict[str, Any]) -> dict[str, Any]:
        self._require_helm_release_target_mode(target_ref)
        namespace = self._require_target_field(target_ref, "namespace")
        self._authorize_namespace(namespace)
        release_name = self._require_target_field(target_ref, "release_name")
        output = self._run_helm_command(
            ["status", release_name, "--namespace", namespace, "--output", "json"]
        )
        try:
            release = json.loads(output)
        except json.JSONDecodeError as exc:
            raise ValueError("Helm release response is not valid JSON") from exc
        if not isinstance(release, dict) or not release:
            raise ValueError("Helm release response must be a non-empty object")
        return release

    def _run_helm_command(self, args: list[str]) -> str:
        command = ["helm", *args]
        env = os.environ.copy()
        with self._temporary_kubeconfig_path() as kubeconfig_path:
            if kubeconfig_path:
                env["KUBECONFIG"] = kubeconfig_path
            try:
                completed = subprocess.run(
                    command,
                    check=True,
                    capture_output=True,
                    text=True,
                    env=env,
                    timeout=runtime_operation_policy(self.runtime_connection).write_timeout_seconds,
                )
            except subprocess.TimeoutExpired as exc:
                raise RuntimeError(f"Helm command timed out: {' '.join(args)}") from exc
            except FileNotFoundError as exc:
                raise RuntimeError(
                    "Missing Helm binary required by KubernetesRuntimeAdapter"
                ) from exc
            except subprocess.CalledProcessError as exc:
                message = (exc.stderr or exc.stdout or str(exc)).strip()
                raise RuntimeError(message or "Helm command failed") from exc
        return completed.stdout

    @staticmethod
    def _parse_helm_release_revision(release: dict[str, Any]) -> int | None:
        for key in (("revision",) if "revision" in release else ("version",)):
            value = release.get(key)
            if isinstance(value, int) and not isinstance(value, bool) and value > 0:
                return value
            if isinstance(value, str) and value.strip().isdigit() and int(value.strip()) > 0:
                return int(value.strip())
        return None

    @contextmanager
    def _temporary_kubeconfig_path(self):
        kubeconfig = self.runtime_connection.secrets.get("kubeconfig")
        if not isinstance(kubeconfig, str) or not kubeconfig.strip():
            yield None
            return

        temp_file = tempfile.NamedTemporaryFile("w", delete=False)
        try:
            temp_file.write(kubeconfig)
            temp_file.flush()
            temp_file.close()
            yield temp_file.name
        finally:
            try:
                os.unlink(temp_file.name)
            except FileNotFoundError:
                pass

    def _list_workloads(self, apps_api, namespace: str) -> list[dict[str, Any]]:
        workloads: list[dict[str, Any]] = []

        for deployment in apps_api.list_namespaced_deployment(namespace).items:
            workloads.append(self._workload_from_obj("Deployment", deployment))
        for statefulset in apps_api.list_namespaced_stateful_set(namespace).items:
            workloads.append(self._workload_from_obj("StatefulSet", statefulset))
        for daemonset in apps_api.list_namespaced_daemon_set(namespace).items:
            workloads.append(self._workload_from_obj("DaemonSet", daemonset))

        return workloads

    @staticmethod
    def _readiness_fields(value):
        def make_json_safe(item):
            if item is None or isinstance(item, str | int | float | bool):
                return item
            if isinstance(item, datetime | date):
                return item.isoformat()
            if hasattr(item, "to_dict"):
                return make_json_safe(item.to_dict())
            if isinstance(item, dict):
                return {key: make_json_safe(nested) for key, nested in item.items()}
            if isinstance(item, list | tuple):
                return [make_json_safe(nested) for nested in item]
            if hasattr(item, "__dict__"):
                return {
                    key: make_json_safe(nested)
                    for key, nested in vars(item).items()
                    if not key.startswith("_")
                }
            return {}

        converted = make_json_safe(value)
        return {} if converted is None else converted

    def _workload_from_obj(self, kind: str, obj) -> dict[str, Any]:
        containers = obj.spec.template.spec.containers if obj.spec and obj.spec.template else []
        labels = getattr(obj.metadata, "labels", None) or {}
        annotations = getattr(obj.metadata, "annotations", None) or {}
        return {
            "kind": kind,
            "name": obj.metadata.name,
            # Preserve controller identity/status for durable rollout observation.
            "metadata": self._readiness_fields(obj.metadata),
            "spec": self._readiness_fields(obj.spec),
            "api_spec": kubernetes_recovery.api_spec(obj.spec),
            "status": self._readiness_fields(getattr(obj, "status", None)),
            "labels": labels if isinstance(labels, dict) else {},
            "annotations": annotations if isinstance(annotations, dict) else {},
            "containers": [
                {"name": container.name, "image": container.image} for container in containers or []
            ],
        }

    def _get_workload(
        self, kind: str, name: str, namespace: str, *, request_timeout: float | None = None
    ) -> dict[str, Any]:
        apps_api = self._get_apps_api()
        options = {"_request_timeout": request_timeout} if request_timeout is not None else {}
        from kubernetes.client import AppsV1Api

        if isinstance(apps_api, AppsV1Api):
            # Preserve fields unknown to the installed SDK before deserialization.
            methods = {
                "Deployment": "deployment",
                "StatefulSet": "stateful_set",
                "DaemonSet": "daemon_set",
            }
            self._validate_workload_kind(kind)
            response = getattr(apps_api, f"read_namespaced_{methods[kind]}")(
                name, namespace, _preload_content=False, **options
            )
            try:
                raw = json.loads(response.data)
                obj = apps_api.api_client.deserialize(response, f"V1{kind}")
                workload = self._workload_from_obj(kind, obj)
                workload["api_spec"] = kubernetes_recovery.normalize_spec(raw["spec"])
                return workload
            finally:
                response.release_conn()
        if kind == "Deployment":
            workload = apps_api.read_namespaced_deployment(name, namespace, **options)
        elif kind == "StatefulSet":
            workload = apps_api.read_namespaced_stateful_set(name, namespace, **options)
        elif kind == "DaemonSet":
            workload = apps_api.read_namespaced_daemon_set(name, namespace, **options)
        else:
            raise ValueError("Unsupported Kubernetes workload kind")
        return self._workload_from_obj(kind, workload)

    def _group_helm_release_workloads(
        self,
        workloads: list[dict[str, Any]],
        namespace: str,
    ) -> dict[tuple[str, str], list[dict[str, Any]]]:
        grouped: dict[tuple[str, str], list[dict[str, Any]]] = {}
        for workload in workloads:
            release_name = self._get_helm_release_name(workload)
            if not release_name:
                continue
            release_namespace = self._get_helm_release_namespace(workload) or namespace
            grouped.setdefault((release_namespace, release_name), []).append(workload)
        return grouped

    def _build_helm_release_target(
        self,
        discovery_namespace: str,
        workloads: list[dict[str, Any]],
    ) -> RuntimeTarget:
        first_workload = workloads[0]
        release_name = self._get_helm_release_name(first_workload) or "-"
        release_namespace = self._get_helm_release_namespace(first_workload) or discovery_namespace
        release_metadata = self._get_helm_release_chart_metadata(release_namespace, release_name)
        chart_name = release_metadata.get("chart_name") or self._get_helm_chart_name(first_workload)
        chart_version = release_metadata.get("chart_version") or self._get_helm_chart_version(
            first_workload
        )
        app_version = release_metadata.get("app_version") or next(
            (
                value
                for workload in workloads
                if (value := self._get_label(workload, "app.kubernetes.io/version"))
            ),
            None,
        )
        workload_refs = [
            {"kind": workload["kind"], "name": workload["name"]}
            for workload in sorted(workloads, key=lambda item: (item["kind"], item["name"]))
        ]
        target_ref: dict[str, Any] = {
            "mode": "helm_release",
            "namespace": release_namespace,
            "release_name": release_name,
            "workloads": workload_refs,
            "service_count": len(workload_refs),
        }
        if chart_name:
            target_ref["chart_name"] = chart_name
        if chart_version:
            target_ref["chart_version"] = chart_version
        if app_version:
            target_ref["app_version"] = app_version
        return RuntimeTarget(
            runtime_type="kubernetes",
            name=f"helm/{release_name}",
            target_ref=target_ref,
            image=None,
        )

    def _get_helm_release_chart_metadata(self, namespace: str, release_name: str) -> dict[str, str]:
        facts = self._helm_release_facts(
            {"mode": "helm_release", "namespace": namespace, "release_name": release_name},
            lenient=True,
        )
        return {
            key: value
            for key, value in (
                ("chart_name", facts.chart_name),
                ("chart_version", facts.chart_version),
                ("app_version", facts.app_version),
            )
            if value
        }

    @staticmethod
    def _log_optional_helm_metadata_failure(
        command: str,
        namespace: str,
        release_name: str,
        exc: Exception,
    ) -> None:
        logger.warning(
            "Optional Helm %s metadata unavailable for release %s in namespace %s: %s",
            command,
            release_name,
            namespace,
            exc,
        )

    @staticmethod
    def _get_helm_release_name(workload: dict[str, Any]) -> str | None:
        labels = workload.get("labels") or {}
        annotations = workload.get("annotations") or {}
        managed_by = labels.get("app.kubernetes.io/managed-by")
        release_name = annotations.get("meta.helm.sh/release-name")
        if managed_by == "Helm" and isinstance(release_name, str) and release_name.strip():
            return release_name.strip()
        return None

    @staticmethod
    def _get_helm_release_namespace(workload: dict[str, Any]) -> str | None:
        annotations = workload.get("annotations") or {}
        namespace = annotations.get("meta.helm.sh/release-namespace")
        return namespace.strip() if isinstance(namespace, str) and namespace.strip() else None

    @staticmethod
    def _get_label(workload: dict[str, Any], key: str) -> str | None:
        labels = workload.get("labels") or {}
        value = labels.get(key)
        return value.strip() if isinstance(value, str) and value.strip() else None

    def _get_helm_chart_name(self, workload: dict[str, Any]) -> str | None:
        chart = self._get_label(workload, "helm.sh/chart")
        name, _ = _split_chart_reference(chart)
        return name or (chart if chart and "-" not in chart else None)

    def _get_helm_chart_version(self, workload: dict[str, Any]) -> str | None:
        _, version = _split_chart_reference(self._get_label(workload, "helm.sh/chart"))
        return version

    def _workload_containers(self, workload: dict[str, Any]) -> list[dict[str, str]]:
        containers = workload.get("containers") or []
        return [
            container
            for container in containers
            if isinstance(container.get("name"), str)
            and container["name"].strip()
            and isinstance(container.get("image"), str)
            and container["image"].strip()
        ]

    def _container_by_name(
        self, workload: dict[str, Any], required_name: str
    ) -> dict[str, str] | None:
        for container in self._workload_containers(workload):
            if container.get("name") == required_name:
                return container
        return None
