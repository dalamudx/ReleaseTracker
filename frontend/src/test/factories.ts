import type { ExecutorListItem, DeploymentEnvironment, TrackerStatus } from "@/api/types"

/** A fresh connection for each test; callers override only the fields they exercise. */
export function createDeploymentEnvironment(overrides: Partial<DeploymentEnvironment> = {}): DeploymentEnvironment {
  return {
    id: overrides.id ?? 1,
    name: overrides.name ?? "docker-prod",
    type: overrides.type ?? "docker",
    enabled: overrides.enabled ?? true,
    config: overrides.config ?? {},
    secrets: overrides.secrets ?? {},
    endpoint: overrides.endpoint ?? null,
    description: overrides.description ?? null,
  }
}

export function createExecutor(overrides: Partial<ExecutorListItem> = {}): ExecutorListItem {
  return {
    id: 1,
    name: "sample-executor",
    deployment_environment_type: "docker",
    deployment_environment_id: 1,
    tracker_name: "sample-tracker",
    tracker_source_id: 1,
    channel_name: "stable",
    enabled: true,
    update_mode: "manual",
    image_selection_mode: "replace_tag_on_current_image",
    image_reference_mode: "digest",
    target_ref: { mode: "container", container_id: "abc123", container_name: "sample" },
    ...overrides,
  }
}

export function createReleaseExecutor(overrides: Partial<ExecutorListItem> = {}): ExecutorListItem {
  return createExecutor({
    name: "release-api",
    tracker_name: "release-tracker",
    target_ref: { mode: "container", container_id: "abc123", container_name: "release-api" },
    description: null,
    deployment_environment_name: "docker-prod",
    status: null,
    ...overrides,
  })
}

export function createTracker(overrides: Partial<TrackerStatus> = {}): TrackerStatus {
  return {
    id: 1,
    name: "tracker",
    enabled: true,
    description: null,
    primary_changelog_source_key: "image",
    sources: [],
    interval: 360,
    version_sort_mode: "published_at",
    fetch_limit: 10,
    fetch_timeout: 15,
    fallback_tags: false,
    github_fetch_mode: "rest_first",
    channels: [],
    status: {
      last_check: null, last_version: null, error: null,
      source_count: 0, enabled_source_count: 0, source_types: [],
    },
    ...overrides,
  }
}
