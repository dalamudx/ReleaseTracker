"""Released scheduler evidence: actual repository requests and retained body on failures."""

import asyncio
import json
from types import SimpleNamespace
from unittest.mock import patch

import httpx
from releasetracker.models import (
    AggregateTracker,
    Release,
    TrackerSource,
    TrackerReleaseNotesConfig,
)
from releasetracker.scheduler_aggregate_support import ReleaseSchedulerAggregateSupport


async def run():
    body = "# Changelog\r\n\r\n## [v1.2.3](https://example.invalid/tag) - 2026-01-01\r\nsummary\r\n### Fixes\r\nfirst\r\n### Other\r\nsecond\r\n## 1.2.2\r\nold\n"
    cases = [
        ("github-section", "github", {}, body),
        ("gitlab-default", "gitlab", {}, body),
        ("gitea-release", "gitea", {"ref_strategy": "release_tag"}, body),
        (
            "gitlab-ref",
            "gitlab",
            {
                "ref_strategy": "configured_ref",
                "ref": "release/v1",
                "path_template": "notes {major}/{version}.md",
            },
            body,
        ),
        (
            "subheading",
            "github",
            {
                "extraction_mode": "version_section_from_subheading",
                "subheading_prefix": "FIX",
            },
            body,
        ),
        ("whole-file", "github", {"extraction_mode": "whole_file"}, body),
        (
            "templated-heading",
            "github",
            {"version_heading_template": "# [{tag}]"},
            body,
        ),
        ("missing-heading", "github", {}, "# v2.0\nnope"),
        (
            "missing-subheading",
            "github",
            {
                "extraction_mode": "version_section_from_subheading",
                "subheading_prefix": "absent",
            },
            body,
        ),
        ("empty-file", "github", {"extraction_mode": "whole_file"}, " \n"),
        ("missing-file", "github", {}, None),
        ("other-source", "github", {}, body),
        ("default-notes", "gitea", {}, body),
        (
            "escaped-braces",
            "github",
            {"path_template": "docs/{{old}}/{major}/{minor}.{patch}.md"},
            body,
        ),
        (
            "string-format",
            "github",
            {"path_template": "changes/{major:0>2}/{version:.3}.md"},
            body,
        ),
        ("indexed", "gitlab", {"path_template": "changes/{tag[0]}/{minor}.md"}, body),
        (
            "repr-conversion",
            "github",
            {"path_template": "docs/{tag!r}/{minor!a}.md"},
            body,
        ),
        (
            "nested-width",
            "gitea",
            {"path_template": "{major:0>{patch}}/{version:.{minor}}.md"},
            body,
        ),
        ("no-precision", "gitlab", {"path_template": "{major:.0}notes.md"}, body),
        ("unknown-field", "gitea", {"path_template": "changes/{branch}.md"}, body),
    ]
    real_client = httpx.AsyncClient
    out = []
    for name, kind, overrides, content in cases:
        calls = []
        credentials = []

        class Storage:
            async def get_credential_by_name(self, key):
                credentials.append(key)
                return SimpleNamespace(token="fixture-only")

        def reply(req):
            calls.append(
                dict(
                    url=str(req.url),
                    accept=req.headers["accept"],
                    auth=(
                        req.headers.get("Authorization")
                        or req.headers.get("PRIVATE-TOKEN")
                        or ""
                    ).replace("fixture-only", "fixture"),
                )
            )
            return httpx.Response(404 if content is None else 200, text=content or "")

        def client(*args, **kwargs):
            return real_client(*args, **kwargs, transport=httpx.MockTransport(reply))

        src = TrackerSource(
            id=1,
            source_key="notes",
            source_type=kind,
            credential_name="notes-credential",
            source_config=(
                {"project": "org/sub/project", "instance": "https://gitlab.invalid"}
                if kind == "gitlab"
                else {
                    "repo": "org/repo",
                    **(
                        {"instance": "https://gitea.invalid"} if kind == "gitea" else {}
                    ),
                }
            ),
        )
        cfg = TrackerReleaseNotesConfig(
            source="release_notes" if name == "default-notes" else "custom_changelog",
            changelog_source_key="notes",
            **overrides,
        )
        tracker = AggregateTracker(name="tracker", sources=[src], release_notes=cfg)
        candidate = Release(
            tracker_name="tracker",
            tracker_type=kind,
            tag_name="v1.2.3",
            name="Release",
            version="1.2.3",
            url="",
            body="original",
            changelog_url="https://example.invalid/original",
        )
        scheduler = ReleaseSchedulerAggregateSupport()
        scheduler.storage = Storage()
        with patch("httpx.AsyncClient", client):
            result, diagnostics = await scheduler._apply_custom_changelog_notes(
                aggregate_tracker=tracker,
                source=src
                if name != "other-source"
                else src.model_copy(update={"source_key": "other"}),
                source_config=SimpleNamespace(fetch_timeout=10),
                releases=[candidate],
            )
        assert len(result) == 1 and result[0].tag_name == candidate.tag_name
        out.append(
            dict(
                name=name,
                kind=kind,
                config=cfg.model_dump(mode="json"),
                input=content,
                calls=calls,
                credentials=credentials,
                body=result[0].body,
                url=result[0].changelog_url,
                warning=bool(diagnostics),
            )
        )
    print(json.dumps(out, sort_keys=True, indent=2))


asyncio.run(run())
