import logging
import re
from datetime import datetime
from typing import Annotated, Any, Literal

import aiosqlite
from fastapi import APIRouter, Depends, HTTPException, Query
from pydantic import BaseModel, ConfigDict, Field, field_validator, model_validator

from ..config import Channel, TrackerConfig
from ..dependencies import get_current_admin_user, get_scheduler, get_storage
from ..models import AggregateTracker, Release, TrackerReleaseNotesConfig, TrackerSource
from ..scheduler import ReleaseScheduler
from ..storage.sqlite import SQLiteStorage
from ..storage import sqlite_selection

router = APIRouter(prefix="/api/trackers", tags=["trackers"])
logger = logging.getLogger(__name__)


def _validate_channel_patterns(channel, path: str) -> None:
    from ..tag_ordering import compile_pattern

    for field in ("include_pattern", "exclude_pattern"):
        if pattern := getattr(channel, field):
            try:
                compile_pattern(pattern)
            except (re.error, OverflowError) as exc:
                problem = exc.msg if isinstance(exc, re.error) else "repetition is too large"
                raise HTTPException(422, f"{path}.{field}: {problem}") from exc


class VersionPreviewPayload(BaseModel):
    channel: Channel
    tags: list[Annotated[str, Field(max_length=256)]] = Field(max_length=100)


@router.post("/version-preview")
async def preview_version_order(
    payload: VersionPreviewPayload,
    _user=Depends(get_current_admin_user),
):
    from ..tag_ordering import (
        history_order_key,
        ordering_issue,
        release_tag_order,
    )
    from ..versioning import (
        container_channel_eligible,
        pinned_alias,
        select_version_candidate,
        tag_specificity,
    )

    _validate_channel_patterns(payload.channel, "channel")
    releases = [
        Release(
            tracker_name="preview",
            tracker_type="container",
            name=tag,
            version=tag,
            tag_name=tag,
            url="",
        )
        for tag in dict.fromkeys(payload.tags)
    ]
    releases = [
        r
        for r in releases
        if SQLiteStorage._release_matches_channel(
            r, payload.channel, channel_source_type="container"
        )
        and container_channel_eligible(r.tag_name, "", payload.channel)
    ]
    exact = pinned_alias(payload.channel)
    winner = select_version_candidate(releases, channel=payload.channel, exact_alias=exact)
    ordered = sorted(
        sorted(releases, key=lambda r: r.tag_name),
        key=lambda r: (history_order_key(r, payload.channel), tag_specificity(r.tag_name)),
        reverse=True,
    )
    return {
        "selected": winner.tag_name if winner else None,
        "reason": (
            (None if winner else ordering_issue(releases, payload.channel))
            if releases
            else "no_eligible_version"
        ),
        "groups": [
            {
                "tag": r.tag_name,
                "family": key.family if (key := release_tag_order(r, payload.channel)) else None,
            }
            for r in ordered
        ],
    }


@router.get("/{tracker_name}/selection-diagnostics", dependencies=[Depends(get_current_admin_user)])
async def selection_diagnostics(
    tracker_name: str,
    storage: Annotated[SQLiteStorage, Depends(get_storage)],
    tracker_source_id: int = Query(gt=0),
    channel_key: str = Query(min_length=1, max_length=256),
    offset: int = Query(0, ge=0),
    limit: int = Query(20, ge=1, le=100),
    search: str = Query("", max_length=200),
):
    from ..tag_ordering import (
        ordering_basis,
        ordering_diagnostics,
        ordering_family_conflicts,
        ordering_issue,
    )
    from ..versioning import pinned_alias

    tracker = await storage.get_aggregate_tracker(tracker_name)
    if tracker is None:
        raise HTTPException(404, "Tracker not found")
    source = next((s for s in tracker.sources if s.id == tracker_source_id and s.enabled), None)
    if source is None:
        raise HTTPException(404, "Tracker source not found")
    channel = next(
        (
            c
            for rank, c in enumerate(sqlite_selection.selection_channels(source))
            if c.enabled
            and (c.release_channel_key or storage._channel_selection_key(c, rank)) == channel_key
        ),
        None,
    )
    if channel is None:
        raise HTTPException(404, "Release channel not found")
    # Read the complete current inventory, independent of pruned release history.
    candidates = sqlite_selection.channel_candidates(
        storage, source, channel, await sqlite_selection.source_candidates(storage, source)
    )
    reason = None if pinned_alias(channel) else ordering_issue(candidates, channel)
    families = ordering_family_conflicts(candidates, channel)
    basis = ordering_basis(candidates, channel)
    rows = ordering_diagnostics(candidates, channel)
    query = search.strip().casefold()
    matching = [r for r in rows if query in r["tag"].casefold()]
    return {
        "source_label": source.source_key,
        "channel_name": channel.name,
        "include_pattern": channel.include_pattern,
        "exclude_pattern": channel.exclude_pattern,
        "candidate_count": len(candidates),
        "affected_count": len(rows),
        "reason": reason,
        "ordering_basis": basis,
        "conflicting_families": families,
        "items": matching[offset : offset + limit],
        "total": len(matching),
    }


class AggregateTrackerPayload(BaseModel):
    model_config = ConfigDict(populate_by_name=True, extra="forbid")

    name: str
    enabled: bool = True
    description: str | None = None
    changelog_policy: Literal["primary_source"] = "primary_source"
    primary_changelog_source_key: str
    release_notes: TrackerReleaseNotesConfig = Field(default_factory=TrackerReleaseNotesConfig)
    sources: Annotated[list[TrackerSource], Field(min_length=1)]
    interval: int = 360
    version_sort_mode: Literal["semver"] = "semver"

    @field_validator("version_sort_mode", mode="before")
    @classmethod
    def migrate_version_sort_mode(cls, value):
        return "semver" if value == "published_at" else value

    fetch_limit: int = 10
    fetch_timeout: int = 15
    fallback_tags: bool = False
    github_fetch_mode: Literal["graphql_first", "rest_first"] = "rest_first"
    channels: list[Channel] = Field(default_factory=list)

    @model_validator(mode="after")
    def validate_payload(self):
        for i, channel in enumerate(self.channels):
            _validate_channel_patterns(channel, f"channels[{i}]")
        for i, source in enumerate(self.sources):
            for j, channel in enumerate(source.release_channels):
                _validate_channel_patterns(channel, f"sources[{i}].release_channels[{j}]")
        AggregateTracker(
            name=self.name,
            enabled=self.enabled,
            description=self.description,
            changelog_policy=self.changelog_policy,
            primary_changelog_source_key=self.primary_changelog_source_key,
            release_notes=self.release_notes,
            sources=self.sources,
        )
        return self

    def to_aggregate_tracker(self) -> AggregateTracker:
        return AggregateTracker(
            name=self.name,
            enabled=self.enabled,
            description=self.description,
            changelog_policy=self.changelog_policy,
            primary_changelog_source_key=self.primary_changelog_source_key,
            release_notes=self.release_notes,
            sources=self.sources,
        )

    def to_runtime_config(self) -> TrackerConfig:
        aggregate_tracker = self.to_aggregate_tracker()
        selected_source = next(
            (
                source
                for source in aggregate_tracker.sources
                if source.source_key == aggregate_tracker.primary_changelog_source_key
            ),
            aggregate_tracker.sources[0],
        )
        source_config = selected_source.source_config
        return TrackerConfig(
            name=aggregate_tracker.name,
            type=selected_source.source_type,
            enabled=aggregate_tracker.enabled,
            repo=source_config.get("repo"),
            project=source_config.get("project"),
            instance=source_config.get("instance"),
            chart=source_config.get("chart"),
            image=source_config.get("image"),
            registry=source_config.get("registry"),
            credential_name=selected_source.credential_name,
            version_format=source_config.get("version_format", "dotted"),
            interval=self.interval,
            version_sort_mode=self.version_sort_mode,
            fetch_limit=self.fetch_limit,
            fetch_timeout=self.fetch_timeout,
            fallback_tags=self.fallback_tags,
            github_fetch_mode=self.github_fetch_mode,
            channels=self.channels,
        )


def _search_matches(tracker: AggregateTracker, search: str | None) -> bool:
    if not search:
        return True

    search_value = search.strip().lower()
    if not search_value:
        return True

    haystacks = [
        tracker.name,
        tracker.description or "",
        tracker.primary_changelog_source_key or "",
    ]
    for source in tracker.sources:
        haystacks.append(source.source_key)
        haystacks.append(source.source_type)
        haystacks.extend(str(value) for value in source.source_config.values() if value is not None)

    return any(search_value in haystack.lower() for haystack in haystacks)


async def _load_tracker_history_items(
    storage: SQLiteStorage,
    tracker_name: str,
    *,
    search: str | None = None,
    prerelease: bool | None = None,
) -> list[dict[str, Any]]:
    aggregate_tracker = await storage.get_aggregate_tracker(tracker_name)
    if aggregate_tracker is None or aggregate_tracker.id is None:
        return []

    enabled_channels = [
        channel
        for channel in storage.authoritative_release_channels_for_tracker(aggregate_tracker)
        if channel.get("enabled", True)
    ]

    db = await storage._get_connection()
    db.row_factory = aiosqlite.Row
    rows = await (
        await db.execute(
            """
            SELECT trh.id AS tracker_release_history_id,
                   trh.identity_key,
                   trh.version AS tracker_version,
                   trh.digest,
                   trh.created_at AS tracker_created_at,
                   srh.id AS primary_source_release_history_id,
                   srh.source_type AS primary_source_type,
                   ats.source_key AS primary_source_key,
                   srh.name,
                   srh.tag_name,
                   srh.version AS display_version,
                   srh.published_at,
                   srh.url,
                   srh.changelog_url,
                   srh.prerelease,
                   srh.body,
                   srh.commit_sha,
                   srh.raw_payload
            FROM tracker_release_history trh
            JOIN source_release_history srh ON srh.id = trh.primary_source_release_history_id
            LEFT JOIN aggregate_tracker_sources ats ON ats.id = srh.tracker_source_id
            WHERE trh.aggregate_tracker_id = ?
              AND trh.merged_into_tracker_release_history_id IS NULL
            ORDER BY srh.published_at DESC, trh.id DESC
            """,
            (aggregate_tracker.id,),
        )
    ).fetchall()

    contributions_by_history_id = await _load_current_source_contributions(
        storage, [int(row["tracker_release_history_id"]) for row in rows]
    )
    items: list[dict[str, Any]] = []
    normalized_search = search.strip().lower() if search else None
    for row in rows:
        is_prerelease = bool(row["prerelease"])
        if prerelease is not None and prerelease != is_prerelease:
            continue

        raw_payload = storage._load_json(row["raw_payload"])
        item = {
            "tracker_name": tracker_name,
            "tracker_release_history_id": row["tracker_release_history_id"],
            "identity_key": row["identity_key"],
            "version": row["display_version"] or row["tracker_version"],
            "digest": row["digest"],
            "name": row["name"],
            "tag_name": row["tag_name"],
            "app_version": raw_payload.get("appVersion"),
            "chart_version": raw_payload.get("chartVersion"),
            "published_at": row["published_at"],
            "url": row["url"],
            "changelog_url": row["changelog_url"],
            "prerelease": is_prerelease,
            "body": row["body"],
            "channel_name": raw_payload.get("channel_name"),
            "commit_sha": row["commit_sha"],
            "primary_source": (
                {
                    "source_key": row["primary_source_key"],
                    "source_type": row["primary_source_type"],
                    "source_release_history_id": row["primary_source_release_history_id"],
                }
                if row["primary_source_release_history_id"] is not None
                else None
            ),
            "created_at": row["tracker_created_at"],
            "source_contributions": contributions_by_history_id.get(
                int(row["tracker_release_history_id"]), []
            ),
        }
        if not item["source_contributions"]:
            continue
        item["aliases"] = list(
            dict.fromkeys(
                alias
                for contribution in item["source_contributions"]
                for alias in contribution.get("aliases", [])
            )
        )
        item["artifacts"] = _build_artifact_summaries(item["source_contributions"])

        matched_channel_name: str | None = item["channel_name"]
        if not item["channel_name"] and enabled_channels:
            release_for_channel = Release(
                tracker_name=tracker_name,
                tracker_type=row["primary_source_type"] or "github",
                version=item["version"] or "",
                tag_name=item["tag_name"] or item["version"] or item["identity_key"],
                name=item["name"] or item["tag_name"] or item["version"] or item["identity_key"],
                url=item["url"] or "",
                published_at=(
                    datetime.fromisoformat(item["published_at"]) if item["published_at"] else None
                ),
                prerelease=bool(item["prerelease"]),
                body=item["body"],
                changelog_url=item["changelog_url"],
                channel_name=item["channel_name"],
                commit_sha=item["commit_sha"],
            )
            for channel in enabled_channels:
                if storage._release_matches_channel(
                    release_for_channel,
                    channel,
                    channel_source_type=channel.get("source_type"),
                ):
                    matched_channel_name = channel.get("name")
                    break

        if enabled_channels and not matched_channel_name:
            continue

        item["channel_name"] = matched_channel_name

        if normalized_search:
            haystacks = [
                item["name"] or "",
                item["tag_name"] or "",
                item["version"] or "",
                item["identity_key"] or "",
            ]
            if not any(normalized_search in str(haystack).lower() for haystack in haystacks):
                continue
        items.append(item)

    return items


def _source_published_at_provenance(
    *,
    source_type: str,
    raw_payload: dict[str, Any],
    published_at: str | None,
    observed_at: str | None,
) -> str:
    if published_at and raw_payload.get("published_at_source") in {"source", "upstream_release"}:
        return "upstream_release"
    return "unknown"


async def _load_current_source_contributions(
    storage: SQLiteStorage,
    tracker_release_history_ids: list[int],
) -> dict[int, list[dict[str, Any]]]:
    if not tracker_release_history_ids:
        return {}

    db = await storage._get_connection()
    db.row_factory = aiosqlite.Row
    placeholders = ", ".join("?" for _ in tracker_release_history_ids)
    rows = await (
        await db.execute(
            f"""
            SELECT trhs.tracker_release_history_id,
                   trhs.contribution_kind,
                   srh.id AS source_release_history_id,
                   srh.source_type,
                   ats.source_key,
                   srh.version,
                   srh.tag_name,
                   srh.published_at,
                   srh.url,
                   srh.changelog_url,
                   srh.prerelease,
                   srh.body,
                   srh.digest,
                   srh.raw_payload,
                   srh.first_observed_at
            FROM tracker_release_history_sources trhs
            JOIN tracker_release_history trh ON trh.id = trhs.tracker_release_history_id
            JOIN source_release_history srh ON srh.id = trhs.source_release_history_id
            JOIN aggregate_tracker_sources ats
              ON ats.id = srh.tracker_source_id
             AND ats.aggregate_tracker_id = trh.aggregate_tracker_id
            WHERE trhs.tracker_release_history_id IN ({placeholders})
            ORDER BY trhs.tracker_release_history_id ASC,
                     CASE trhs.contribution_kind WHEN 'primary' THEN 0 ELSE 1 END ASC,
                     srh.published_at DESC,
                     srh.id DESC
            """,
            tracker_release_history_ids,
        )
    ).fetchall()

    source_history_ids = [int(row["source_release_history_id"]) for row in rows]
    aliases_by_source_history_id = await storage.get_source_release_aliases_by_history_ids(
        source_history_ids
    )
    current_aliases_by_source_history_id = (
        await storage.get_current_source_release_aliases_by_history_ids(source_history_ids)
    )
    contributions_by_history_id: dict[int, list[dict[str, Any]]] = {
        tracker_release_history_id: [] for tracker_release_history_id in tracker_release_history_ids
    }
    for row in rows:
        source_history_id = int(row["source_release_history_id"])
        aliases = (
            current_aliases_by_source_history_id.get(source_history_id, [])
            if row["source_type"] == "container"
            else aliases_by_source_history_id.get(source_history_id, [])
        )
        if row["source_type"] == "container" and not aliases:
            continue
        raw_payload = storage._load_json(row["raw_payload"])
        contributions_by_history_id[row["tracker_release_history_id"]].append(
            {
                "source_release_history_id": row["source_release_history_id"],
                "source_key": row["source_key"],
                "source_type": (row["source_type"]),
                "contribution_kind": row["contribution_kind"],
                "version": row["version"],
                "tag_name": row["tag_name"],
                "published_at": row["published_at"],
                "artifact_created_at": raw_payload.get("artifact_created_at"),
                "registry_pushed_at": raw_payload.get("registry_pushed_at"),
                "registry_created_at": raw_payload.get("registry_created_at"),
                "registry_modified_at": raw_payload.get("registry_modified_at"),
                "source_created_at": raw_payload.get("source_created_at"),
                "first_observed_at": row["first_observed_at"],
                "published_at_source": _source_published_at_provenance(
                    source_type=row["source_type"],
                    raw_payload=raw_payload,
                    published_at=row["published_at"],
                    observed_at=row["first_observed_at"],
                ),
                "url": row["url"],
                "changelog_url": row["changelog_url"],
                "prerelease": bool(row["prerelease"]),
                "body": row["body"],
                "channel_name": raw_payload.get("channel_name"),
                "digest": row["digest"],
                "app_version": raw_payload.get("appVersion"),
                "chart_version": raw_payload.get("chartVersion"),
                "observed_at": row["first_observed_at"],
                "aliases": [alias["alias"] for alias in aliases],
            }
        )

    return contributions_by_history_id


def _build_artifact_summaries(
    contributions: list[dict[str, Any]],
) -> list[dict[str, Any]]:
    artifacts_by_identity: dict[tuple[str, str], dict[str, Any]] = {}
    for contribution in contributions:
        source_type = str(contribution.get("source_type") or "").strip().lower()
        if source_type not in {"container", "helm"}:
            continue
        digest = str(contribution.get("digest") or "").strip().lower()
        if not digest:
            continue
        if source_type == "helm" and re.fullmatch(r"[0-9a-f]{64}", digest):
            digest = f"sha256:{digest}"
        artifact_type = "container_image" if source_type == "container" else "helm_chart"
        identity = (artifact_type, digest)
        artifact = artifacts_by_identity.setdefault(
            identity,
            {
                "artifact_type": artifact_type,
                "digest": digest,
                "version": (
                    contribution.get("chart_version")
                    if source_type == "helm"
                    else contribution.get("version")
                ),
                "published_at": contribution.get("published_at"),
                **{
                    key: contribution.get(key)
                    for key in (
                        "artifact_created_at",
                        "source_created_at",
                        "registry_pushed_at",
                        "registry_created_at",
                        "registry_modified_at",
                        "first_observed_at",
                    )
                },
                "aliases": [],
                "source_keys": [],
            },
        )
        artifact["aliases"] = list(
            dict.fromkeys([*artifact["aliases"], *contribution.get("aliases", [])])
        )
        source_key = contribution.get("source_key")
        if source_key and source_key not in artifact["source_keys"]:
            artifact["source_keys"].append(source_key)
    return list(artifacts_by_identity.values())


def _serialize_current_summary(summary: dict[str, Any] | None) -> dict[str, Any] | None:
    if summary is None:
        return None

    primary_source = summary["primary_source"]
    return {
        "tracker_release_history_id": summary["tracker_release_history_id"],
        "identity_key": summary["identity_key"],
        "version": summary["version"],
        "digest": summary["digest"],
        "published_at": summary["published_at"],
        "name": summary["name"],
        "tag_name": summary["tag_name"],
        "channel_name": summary["release"].channel_name,
        "prerelease": summary["prerelease"],
        "url": summary["url"],
        "changelog_url": summary["changelog_url"],
        "body": summary["body"],
        "primary_source": (
            {
                **primary_source,
                "source_type": (primary_source["source_type"]),
            }
            if primary_source is not None
            else None
        ),
    }


async def _build_container_source_release_channel_current_values(
    storage: SQLiteStorage,
    tracker: AggregateTracker,
    runtime_config: TrackerConfig | None,
) -> dict[str, dict[str, dict[str, Any]]]:
    values = {}
    for source in tracker.sources:
        if source.source_type != "container" or not source.release_channels:
            continue
        source_values: dict[str, dict[str, Any]] = {}
        snapshots = {
            item["channel_key"]: item
            for item in await sqlite_selection.snapshots(storage, tracker.id)
            if item["tracker_source_id"] == source.id
        }
        for channel_rank, channel in enumerate(source.release_channels):
            key = storage._channel_selection_key(channel, channel_rank)
            snapshot = snapshots.get(key)
            if not channel.enabled or not snapshot or not snapshot["release_payload"]:
                continue
            release = Release.model_validate_json(snapshot["release_payload"])
            source_values[key] = {
                "last_version": release.tag_name,
                "display_version": release.logical_version or release.version,
                "deploy_alias": release.tag_name,
                "digest": release.artifact_digest or release.commit_sha,
                "aliases": list(release.aliases),
                "selection_state": snapshot["state"],
            }
        values[source.source_key] = source_values
    return values


def _augment_release_channels_with_current_values(
    storage: SQLiteStorage,
    channels: list[Any],
    values_by_key: dict[str, dict[str, Any]],
) -> list[dict[str, Any]]:
    result: list[dict[str, Any]] = []
    for channel_rank, channel in enumerate(channels):
        payload = channel.model_dump(mode="json")
        values = values_by_key.get(storage._channel_selection_key(channel, channel_rank))
        if values is not None:
            payload.update(values)
        result.append(payload)
    return result


async def _build_tracker_current_view(
    storage: SQLiteStorage,
    tracker: AggregateTracker,
) -> dict[str, Any]:
    tracker_status = await storage.get_tracker_current_status_derivation(tracker.name)
    latest_summary = await storage.get_tracker_latest_current_release_summary(tracker.name)
    current_rows = await storage.get_tracker_current_release_rows(tracker.name)
    runtime_config = await storage.get_tracker_config(tracker.name)
    sort_mode = runtime_config.version_sort_mode if runtime_config is not None else "published_at"
    runtime_channels = runtime_config.channels if runtime_config is not None else []

    columns = [
        {
            "channel_key": storage._channel_selection_key(channel, channel_rank),
            "channel_name": channel.get("name"),
            "tracker_source_id": channel.get("tracker_source_id"),
            "channel_type": channel.get("type"),
            "enabled": channel.get("enabled", True),
            "channel_rank": channel_rank,
        }
        for channel_rank, channel in enumerate(
            storage.authoritative_release_channels_for_tracker(tracker)
        )
    ]
    enabled_columns = [column for column in columns if column["enabled"]]

    history_releases = await storage.get_tracker_release_history_releases(tracker.id)
    history_by_id = {release.id: release for release in history_releases}
    projection_releases = []
    for row in current_rows:
        release = row["release"]
        history_release = history_by_id.get(row["tracker_release_history_id"])
        if history_release is not None:
            release = release.model_copy(
                update={
                    "aliases": history_release.aliases,
                    "alias_references": history_release.alias_references,
                }
            )
        projection_releases.append(release.model_copy(update={"tracker_name": tracker.name}))

    channel_winners = storage.select_best_releases_by_channel(
        projection_releases,
        runtime_channels,
        sort_mode=sort_mode,
        use_immutable_identity=True,
        use_source_aliases=True,
    )
    channel_keys_by_identity: dict[str, list[str]] = {}
    for column in enabled_columns:
        channel_key = column["channel_key"]
        winner = channel_winners.get(channel_key)
        if winner is None:
            continue
        identity_key = storage.release_identity_key_for_source(
            winner,
            source_type=winner.tracker_type,
        )
        channel_keys_by_identity.setdefault(identity_key, []).append(channel_key)

    contributions_by_history_id = await _load_current_source_contributions(
        storage,
        [
            row["tracker_release_history_id"]
            for row in current_rows
            if row["tracker_release_history_id"] is not None
        ],
    )

    rows: list[dict[str, Any]] = []
    for row in current_rows:
        contributions = row.get("source_contributions") or contributions_by_history_id.get(
            row["tracker_release_history_id"], []
        )
        selected_channel_keys = row.get(
            "channel_keys", channel_keys_by_identity.get(row["identity_key"], [])
        )
        rows.append(
            {
                "tracker_release_history_id": row["tracker_release_history_id"],
                "identity_key": row["identity_key"],
                "version": row["version"],
                "digest": row["digest"],
                "published_at": row["published_at"],
                "matched_channel_count": len(selected_channel_keys),
                "channel_keys": selected_channel_keys,
                "primary_source": (
                    {
                        **row["primary_source"],
                        "source_type": (row["primary_source"]["source_type"]),
                    }
                    if row["primary_source"] is not None
                    else None
                ),
                "source_contributions": contributions,
                "artifacts": _build_artifact_summaries(contributions),
                "aliases": list(
                    dict.fromkeys(
                        alias
                        for contribution in contributions
                        for alias in contribution.get("aliases", [])
                    )
                ),
                "selection_state": row.get("selection_state", "ready"),
                "selection_reason": row.get("selection_reason"),
                "selection_revision": row.get("selection_revision"),
                "cells": {
                    column["channel_key"]: (
                        {
                            "channel_key": column["channel_key"],
                            "channel_type": column["channel_type"],
                            "selected": True,
                        }
                        if column["channel_key"] in selected_channel_keys
                        else None
                    )
                    for column in columns
                    if column["enabled"]
                },
            }
        )

    return {
        "tracker": {
            "name": tracker.name,
        },
        "status": {
            "last_check": tracker_status["last_check"],
            "last_version": tracker_status["latest_version"],
            "error": tracker_status["error"],
        },
        "latest_release": _serialize_current_summary(latest_summary),
        "channel_selections": [
            {
                key: item[key]
                for key in (
                    "tracker_source_id",
                    "channel_key",
                    "channel_name",
                    "state",
                    "reason",
                    "revision",
                )
            }
            for item in await sqlite_selection.snapshots(storage, tracker.id)
        ],
        "matrix": {
            "columns": columns,
            "rows": rows,
        },
        "projected_at": tracker_status["projected_at"],
    }


async def _build_tracker_response(
    storage: SQLiteStorage,
    tracker: AggregateTracker,
    *,
    current_status_map: dict[str, dict[str, Any]] | None = None,
    runtime_configs: dict[str, TrackerConfig | None] | None = None,
) -> dict[str, Any]:
    runtime_config = (
        runtime_configs.get(tracker.name)
        if runtime_configs is not None
        else await storage.get_tracker_config(tracker.name)
    )
    tracker_status = (
        current_status_map.get(tracker.name) if current_status_map is not None else None
    )
    if tracker_status is None:
        tracker_status = await storage.get_tracker_current_status_derivation(tracker.name)

    enabled_sources = [source for source in tracker.sources if source.enabled]
    source_channel_values = await _build_container_source_release_channel_current_values(
        storage,
        tracker,
        runtime_config,
    )
    sources = []
    for source in tracker.sources:
        source_payload = source.model_dump(mode="json")
        if source.source_type == "container":
            source_payload["release_channels"] = _augment_release_channels_with_current_values(
                storage,
                source.release_channels,
                source_channel_values.get(source.source_key, {}),
            )
        sources.append(source_payload)

    return {
        "id": tracker.id,
        "name": tracker.name,
        "enabled": tracker.enabled,
        "description": tracker.description,
        "primary_changelog_source_key": tracker.primary_changelog_source_key,
        "release_notes": tracker.release_notes.model_dump(mode="json"),
        "interval": runtime_config.interval if runtime_config else 360,
        "version_sort_mode": runtime_config.version_sort_mode if runtime_config else "published_at",
        "fetch_limit": runtime_config.fetch_limit if runtime_config else 10,
        "fetch_timeout": runtime_config.fetch_timeout if runtime_config else 15,
        "fallback_tags": runtime_config.fallback_tags if runtime_config else False,
        "github_fetch_mode": runtime_config.github_fetch_mode if runtime_config else "rest_first",
        "channels": (
            [channel.model_dump() for channel in (runtime_config.channels or [])]
            if runtime_config
            else []
        ),
        "sources": sources,
        "status": {
            "last_check": tracker_status["last_check"] if tracker_status else None,
            "last_version": tracker_status["latest_version"] if tracker_status else None,
            "error": tracker_status["error"] if tracker_status else None,
            "source_count": len(tracker.sources),
            "enabled_source_count": len(enabled_sources),
            "source_types": sorted({(source.source_type) for source in tracker.sources}),
        },
        "created_at": tracker.created_at,
        "updated_at": tracker.updated_at,
    }


@router.get("", dependencies=[Depends(get_current_admin_user)])
async def get_trackers(
    storage: Annotated[SQLiteStorage, Depends(get_storage)],
    skip: int = 0,
    limit: int = 20,
    search: str | None = None,
):
    await storage.cleanup_blank_tracker_rows()

    paginated_trackers, total = await storage.get_aggregate_trackers_page(
        skip=skip, limit=limit, search=search
    )

    runtime_configs = await storage.get_tracker_runtime_configs_for_aggregate_trackers(
        paginated_trackers
    )
    current_rows_by_tracker_name = (
        await storage.get_tracker_current_release_rows_for_aggregate_trackers(
            paginated_trackers, runtime_configs
        )
    )
    current_status_map = (
        await storage.get_tracker_current_status_derivations_for_aggregate_trackers(
            paginated_trackers, current_rows_by_tracker_name, runtime_configs
        )
    )
    items = [
        await _build_tracker_response(
            storage,
            tracker,
            current_status_map=current_status_map,
            runtime_configs=runtime_configs,
        )
        for tracker in paginated_trackers
    ]
    return {"items": items, "total": total, "skip": skip, "limit": limit}


@router.get("/{tracker_name}", dependencies=[Depends(get_current_admin_user)])
async def get_tracker(tracker_name: str, storage: Annotated[SQLiteStorage, Depends(get_storage)]):
    tracker = await storage.get_aggregate_tracker(tracker_name)
    if not tracker:
        raise HTTPException(status_code=404, detail="Tracker not found")
    return await _build_tracker_response(storage, tracker)


@router.get("/{tracker_name}/config", dependencies=[Depends(get_current_admin_user)])
async def get_tracker_config_detail(
    tracker_name: str, storage: Annotated[SQLiteStorage, Depends(get_storage)]
):
    tracker = await storage.get_aggregate_tracker(tracker_name)
    if not tracker:
        raise HTTPException(status_code=404, detail="Tracker not found")
    return await _build_tracker_response(storage, tracker)


@router.get("/{tracker_name}/releases/history", dependencies=[Depends(get_current_admin_user)])
async def get_tracker_release_history(
    tracker_name: str,
    storage: Annotated[SQLiteStorage, Depends(get_storage)],
    skip: int = 0,
    limit: int = 20,
    search: str | None = None,
    prerelease: bool | None = None,
):
    tracker = await storage.get_aggregate_tracker(tracker_name)
    if tracker is None:
        raise HTTPException(status_code=404, detail="Tracker not found")
    if limit > 100:
        limit = 100

    items = await _load_tracker_history_items(
        storage,
        tracker_name,
        search=search,
        prerelease=prerelease,
    )
    return {
        "tracker": tracker_name,
        "total": len(items),
        "items": items[skip : skip + limit],
        "skip": skip,
        "limit": limit,
    }


@router.get("/{tracker_name}/current", dependencies=[Depends(get_current_admin_user)])
async def get_tracker_current_view(
    tracker_name: str,
    storage: Annotated[SQLiteStorage, Depends(get_storage)],
    channel: str | None = None,
):
    tracker = await storage.get_aggregate_tracker(tracker_name)
    if tracker is None:
        raise HTTPException(status_code=404, detail="Tracker not found")
    if channel is not None:
        if storage.resolve_tracker_release_channel(tracker, channel) is None:
            raise HTTPException(
                status_code=400,
                detail=f"Tracker '{tracker_name}' does not define channel '{channel}'.",
            )
    return await _build_tracker_current_view(storage, tracker)


@router.post("/{tracker_name}/check", dependencies=[Depends(get_current_admin_user)])
async def check_tracker(
    tracker_name: str, scheduler: Annotated[ReleaseScheduler, Depends(get_scheduler)]
):
    try:
        result = await scheduler.check_tracker_now_v2(tracker_name)
        if isinstance(result, dict) and "task_id" in result:
            from fastapi.responses import JSONResponse

            return JSONResponse(status_code=202, content=result)
        return result
    except ValueError as e:
        raise HTTPException(status_code=400, detail=str(e))
    except Exception as e:
        raise HTTPException(status_code=500, detail=f"Check failed: {str(e)}")


@router.post("", dependencies=[Depends(get_current_admin_user)])
async def create_tracker(
    tracker_data: AggregateTrackerPayload,
    storage: Annotated[SQLiteStorage, Depends(get_storage)],
    scheduler: Annotated[ReleaseScheduler, Depends(get_scheduler)],
):
    try:
        aggregate_tracker = tracker_data.to_aggregate_tracker()
        runtime_config = tracker_data.to_runtime_config()
        existing = await storage.get_aggregate_tracker(aggregate_tracker.name)
        if existing:
            raise HTTPException(status_code=400, detail="Tracker name already exists")

        await storage.create_aggregate_tracker(aggregate_tracker)
        await storage.save_tracker_runtime_config(runtime_config)
        persisted_runtime = await storage.get_tracker_config(aggregate_tracker.name)
        if persisted_runtime is None:
            raise HTTPException(
                status_code=500, detail="Failed to write tracker runtime configuration"
            )
        await scheduler.refresh_tracker(aggregate_tracker.name)

        created_tracker = await storage.get_aggregate_tracker(aggregate_tracker.name)
        if created_tracker is None:
            raise HTTPException(status_code=500, detail="Failed to read tracker after creation")
        return await _build_tracker_response(storage, created_tracker)
    except HTTPException:
        raise
    except Exception as e:
        raise HTTPException(status_code=400, detail=f"Create failed: {str(e)}")


@router.put("/{tracker_name}", dependencies=[Depends(get_current_admin_user)])
async def update_tracker(
    tracker_name: str,
    tracker_data: AggregateTrackerPayload,
    storage: Annotated[SQLiteStorage, Depends(get_storage)],
    scheduler: Annotated[ReleaseScheduler, Depends(get_scheduler)],
):
    try:
        aggregate_tracker = tracker_data.to_aggregate_tracker()
        runtime_config = tracker_data.to_runtime_config()
        existing = await storage.get_aggregate_tracker(tracker_name)
        if not existing:
            raise HTTPException(status_code=404, detail="Tracker not found")

        normalized_name = aggregate_tracker.name
        if normalized_name != tracker_name:
            raise HTTPException(status_code=400, detail="Renaming a tracker is not supported")

        await storage.update_aggregate_tracker(
            aggregate_tracker.model_copy(update={"id": existing.id})
        )
        await storage.save_tracker_runtime_config(runtime_config)
        persisted_runtime = await storage.get_tracker_config(tracker_name)
        if persisted_runtime is None:
            raise HTTPException(
                status_code=500, detail="Failed to write tracker runtime configuration"
            )
        await scheduler.refresh_tracker(tracker_name)
        await scheduler.rebuild_tracker_views_from_storage(tracker_name)

        updated_tracker = await storage.get_aggregate_tracker(tracker_name)
        if updated_tracker is None:
            raise HTTPException(status_code=500, detail="Failed to read tracker after update")
        return await _build_tracker_response(storage, updated_tracker)
    except HTTPException:
        raise
    except Exception as e:
        raise HTTPException(status_code=400, detail=f"Update failed: {str(e)}")


@router.delete("/{tracker_name}", dependencies=[Depends(get_current_admin_user)])
async def delete_tracker(
    tracker_name: str,
    storage: Annotated[SQLiteStorage, Depends(get_storage)],
    scheduler: Annotated[ReleaseScheduler, Depends(get_scheduler)],
):
    existing = await storage.get_aggregate_tracker(tracker_name)
    if not existing:
        raise HTTPException(status_code=404, detail="Tracker not found")

    await storage.delete_aggregate_tracker(tracker_name)
    await storage.delete_tracker_config(tracker_name)
    await storage.delete_tracker_status(tracker_name)
    await scheduler.remove_tracker(tracker_name)

    return {"name": tracker_name, "deleted": True}
