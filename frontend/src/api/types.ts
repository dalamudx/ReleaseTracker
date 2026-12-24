export type GitSourceType = 'github' | 'gitlab' | 'gitea' | 'forgejo' | 'gitee' | 'gitcode' | 'cnb'
export type TrackerSourceType = GitSourceType | 'helm' | 'container'
export type TrackerChannelType = TrackerSourceType
export type GitMode = 'release_first' | 'releases' | 'tags'
export type TrackerChangelogPolicy = 'primary_channel' | 'primary_source'
export type ReleaseNotesSource = 'release_notes' | 'custom_changelog'
export type ChangelogRefStrategy = 'default_branch' | 'release_tag' | 'configured_ref'
export type ChangelogExtractionMode = 'whole_file' | 'version_section' | 'version_section_from_subheading'
export type GitHubFetchMode = 'graphql_first' | 'rest_first'

export interface ReleaseNotesSubject {
    tracker_name: string
    tracker_type?: TrackerChannelType | TrackerSourceType
    name: string
    tag_name: string
    version: string
    published_at: string | null
    url: string
    changelog_url?: string | null
    prerelease: boolean
    body?: string | null
    channel_name?: string | null
    channel_type?: ReleaseChannel['type']
    channel_keys?: string[]
}

export interface ReleaseHistoryPrimarySource {
    source_key: string
    source_type: TrackerSourceType
    source_release_history_id: number
}

export interface ReleaseArtifactRevision {
    artifact_type?: "container_image" | "helm_chart"
    digest: string
    version?: string | null
    published_at?: string | null
    artifact_created_at?: string | null
    source_created_at?: string | null
    registry_pushed_at?: string | null
    registry_created_at?: string | null
    registry_modified_at?: string | null
    first_observed_at?: string | null
    aliases: string[]
    source_keys: string[]
}

export interface ReleaseHistoryParams {
    recent?: boolean
    tracker?: string
    skip?: number
    limit?: number
    search?: string
    prerelease?: boolean
    channel?: string
    source_type?: TrackerSourceType
}

export interface ReleaseHistoryItem extends ReleaseNotesSubject {
    tracker_release_history_id: number
    identity_key: string
    digest: string
    app_version?: string | null
    chart_version?: string | null
    commit_sha?: string | null
    primary_source: ReleaseHistoryPrimarySource | null
    aliases?: string[]
    artifacts?: ReleaseArtifactRevision[]
    source_contributions?: TrackerCurrentSourceContribution[]
    created_at: string
}

export interface LatestCurrentReleaseSummary extends ReleaseNotesSubject {
    tracker_release_history_id: number | null
    identity_key: string
    digest: string
    primary_source: ReleaseHistoryPrimarySource | null
    primary_source_type?: TrackerChannelType | null
    projected_at: string | null
}

export interface TrackerCurrentSourceContribution extends ReleaseNotesSubject {
    source_release_history_id: number | null
    source_key: string
    source_type: TrackerSourceType
    contribution_kind: 'primary' | 'supporting'
    digest: string | null
    published_at_source?: 'source' | 'artifact_created' | 'first_observed' | 'upstream_release' | 'unknown'
    artifact_created_at?: string | null
    registry_pushed_at?: string | null
    registry_created_at?: string | null
    registry_modified_at?: string | null
    source_created_at?: string | null
    first_observed_at?: string | null
    app_version?: string | null
    chart_version?: string | null
    observed_at: string
    aliases?: string[]
}

export interface TrackerCurrentMatrixColumn {
    channel_key: string
    channel_type: ReleaseChannel['type']
    enabled: boolean
    channel_rank: number
}

export interface TrackerCurrentMatrixCell {
    channel_key: string
    channel_type: ReleaseChannel['type']
    selected: boolean
}

export interface TrackerCurrentMatrixRow {
    tracker_release_history_id: number | null
    identity_key: string
    version: string
    digest: string
    published_at: string | null
    matched_channel_count: number
    channel_keys: string[]
    primary_source: ReleaseHistoryPrimarySource | null
    aliases?: string[]
    artifacts?: ReleaseArtifactRevision[]
    source_contributions: TrackerCurrentSourceContribution[]
    cells: Record<string, TrackerCurrentMatrixCell | null>
}

export interface TrackerCurrentViewTracker {
    name: string
    primary_changelog_source_key: string | null
    sources: TrackerCurrentMatrixColumn[]
}

export interface SelectionDiagnosticItem {
    tag: string
    reason: string
    family: string | null
    fields: Record<string, string | null>
}

export interface SelectionDiagnostics {
    source_label: string
    channel_name: string
    include_pattern: string | null
    exclude_pattern: string | null
    candidate_count: number
    affected_count: number
    reason: string | null
    ordering_basis: string | null
    conflicting_families: Array<{ family: string; count: number; examples: string[] }>
    items: SelectionDiagnosticItem[]
    total: number
}

export interface TrackerCurrentView {
    tracker: TrackerCurrentViewTracker
    status: {
        last_check: string | null
        last_version: string | null
        error: string | null
    }
    latest_release: LatestCurrentReleaseSummary | null
    channel_selections?: Array<{ tracker_source_id: number; channel_key: string; channel_name: string; state: "ready" | "pending" | "conflict" | "empty"; reason: string | null; revision: string | null }>
    matrix: {
        columns: TrackerCurrentMatrixColumn[]
        rows: TrackerCurrentMatrixRow[]
    }
    projected_at: string | null
}

export interface TrackerReleaseHistoryResponse extends PaginatedResponse<ReleaseHistoryItem> {
    tracker: string
}

export interface UpstreamError {
    status?: number
    code?: string
    message?: string
}

export interface TrackerSourceCheck {
    source_id: number
    last_check: string
    error?: string
    task_id?: number
    upstream?: UpstreamError | null
}

export interface TrackerStatusSummary {
    source_checks?: TrackerSourceCheck[]
    active_checks?: Array<{ task_id: number; state: "queued" | "running" | "retry_wait"; source_ids: number[]; error?: string }>
    last_check: string | null
    last_version: string | null
    error: string | null
    source_count: number
    enabled_source_count: number
    source_types: TrackerSourceType[]
}

export interface TrackerChannel {
    id?: number | null
    aggregate_tracker_id?: number | null
    channel_key: string
    channel_type: TrackerChannelType
    enabled: boolean
    credential_name?: string | null
    channel_config: {
        repo?: string
        project?: string
        instance?: string
        chart?: string
        image?: string
        registry?: string
        fetch_mode?: GitHubFetchMode
        git_mode?: GitMode
        fallback_tags?: boolean
    }
    release_channels?: ReleaseChannelInput[]
    channel_rank: number
    created_at?: string
    updated_at?: string
    source_key?: string
    source_type?: TrackerSourceType
    source_config?: TrackerChannel['channel_config']
    source_rank?: number
}


export interface TrackerReleaseNotesConfig {
    source: ReleaseNotesSource
    changelog_source_key?: string | null
    path_template: string
    ref_strategy: ChangelogRefStrategy
    ref?: string | null
    extraction_mode: ChangelogExtractionMode
    version_heading_template?: string | null
    subheading_prefix?: string | null
}

export type TrackerSource = TrackerChannel

export interface AggregateTracker {
    id?: number | null
    name: string
    enabled: boolean
    description?: string | null
    changelog_policy?: TrackerChangelogPolicy
    primary_changelog_source_key: string | null
    release_notes?: TrackerReleaseNotesConfig
    sources: TrackerChannel[]
    interval: number
    version_sort_mode: 'published_at' | 'semver'
    fetch_limit: number
    fetch_timeout: number
    fallback_tags: boolean
    github_fetch_mode?: GitHubFetchMode
    channels?: ReleaseChannel[]
    status: TrackerStatusSummary
    created_at?: string
    updated_at?: string
}

export type ManualTrackerCheckOutcome = 'completed' | 'skipped' | 'failed'
export type ManualTrackerCheckReason = 'cooldown' | 'already_running'

export interface TrackerStatus extends AggregateTracker {
    type?: TrackerChannelType
    last_check?: string | null
    last_version?: string | null
    error?: string | null
    channel_count?: number
    manual_check_outcome?: ManualTrackerCheckOutcome | null
    manual_check_reason?: ManualTrackerCheckReason | null
}

export interface ReleaseChannelInput {
    release_channel_key?: string
    channel_key?: string
    key?: string
    name: 'stable' | 'prerelease' | 'beta' | 'canary'
    type?: 'release' | 'prerelease' | null
    include_pattern?: string | null
    exclude_pattern?: string | null
    enabled?: boolean
    last_version?: string | null
    display_version?: string | null
    deploy_alias?: string | null
    aliases?: string[]
    digest?: string | null
}

export interface ReleaseChannel extends ReleaseChannelInput {
    release_channel_key: string
    type: 'release' | 'prerelease' | null
    enabled: boolean
}

export interface TrackerConfig {
    name: string
    type: TrackerChannelType | TrackerSourceType
    enabled: boolean
    repo?: string
    project?: string
    instance?: string
    chart?: string
    image?: string        // docker: image name, such as "library/nginx"
    registry?: string     // docker: registry URL; leave empty to default to Docker Hub
    credential_name?: string
    channels?: ReleaseChannelInput[]
    interval?: number
    version_sort_mode?: 'published_at' | 'semver'
    fetch_limit?: number
    fetch_timeout?: number
    fallback_tags?: boolean
    github_fetch_mode?: GitHubFetchMode
    description?: string
}

export interface CanonicalReleaseObservationSummary {
    channel_release_observation_id?: number
    source_release_observation_id: number
    contribution_kind: 'primary' | 'supporting'
    channel_key?: string
    channel_type?: TrackerChannelType
    channel_release_key?: string
    source_key: string
    source_type: TrackerSourceType
    source_release_key: string
    version: string
    app_version?: string | null
    chart_version?: string | null
    tag_name: string
    published_at: string | null
    url: string
}

export interface CanonicalReleaseItem {
    id: number
    canonical_key: string
    version: string
    name: string
    tag_name: string
    published_at: string | null
    url: string
    changelog_url?: string | null
    prerelease: boolean
    body?: string | null
    app_version?: string | null
    chart_version?: string | null
    primary_tracker_channel?: {
        channel_key: string
        channel_type: TrackerChannelType
        channel_release_observation_id: number
    } | null
    primary_source?: {
        source_key: string
        source_type: TrackerSourceType
        source_release_observation_id: number
    } | null
    observations: CanonicalReleaseObservationSummary[]
    created_at: string
    updated_at: string
}

export interface CanonicalReleaseResponse {
    tracker: string
    items: CanonicalReleaseItem[]
}

export interface SourceReleaseObservationItem {
    id: number
    tracker_channel_id?: number
    channel_key?: string
    channel_type?: TrackerChannelType
    channel_rank?: number
    channel_release_key?: string
    tracker_source_id: number
    source_key: string
    source_type: TrackerSourceType
    source_rank: number
    source_release_key: string
    name: string
    tag_name: string
    version: string
    app_version?: string | null
    chart_version?: string | null
    published_at: string | null
    url: string
    changelog_url?: string | null
    prerelease: boolean
    body?: string | null
    commit_sha?: string | null
    raw_payload?: Record<string, unknown>
    observed_at: string
    created_at: string
    updated_at: string
}

export interface SourceReleaseObservationResponse {
    tracker: string
    source_key?: string | null
    items: SourceReleaseObservationItem[]
}

export interface RecentExecution {
    id: number
    kind: 'deploy' | 'recover'
    state: import('./task-types').TaskState | 'blocked'
    target_label: string
    updated_at: number
    from_version?: string
    to_version?: string
    same_tag_update?: boolean
}

export interface ReleaseStats {
    enabled_trackers: number
    failed_trackers: number
    total_executors: number
    enabled_executors: number
    pending_approvals: number
    failed_executions: number
    processing_failures: number
    needs_attention: number
    running_tasks: number
    recent_executions: RecentExecution[]
    unknown_published: number
    total_releases: number
    total_trackers: number
    latest_update: string | null
    daily_stats: Array<{ date: string; channels: Record<string, number> }>
    recent_releases: number
    channel_stats: Record<string, number>
    release_type_stats: Record<string, number>
}

export type CredentialType =
    | GitSourceType
    | 'github_enterprise'
    | 'helm'
    | 'docker'
    | 'docker_runtime'
    | 'podman_runtime'
    | 'kubernetes_runtime'
    | 'portainer_runtime'
    | 'ssh'

export interface RepositoryOption {
    id: number
    name: string
    type: CredentialType
    instance?: string
    registry?: string
}

export interface RepositoryDirectory {
    items: RepositoryOption[]
    addresses: { type: TrackerChannelType; address: string; count: number }[]
}

export interface ApiCredential {
    id: number
    name: string
    type: CredentialType
    token: string
    secrets?: Record<string, unknown>
    secret_keys?: string[]
    auth_method?: 'password' | 'private_key'
    description?: string | null
    created_at: string
    deployment_environments_count?: number
    reference_counts?: Partial<Record<"deployment_environments" | "aggregate_tracker_sources" | "trackers", number>>
}

export interface CredentialReferenceItem {
    id?: number
    name: string
    type: string
    tracker_id?: number
    tracker_name?: string
}

export interface CredentialReferencesResponse {
    credential_id: number
    references: Record<string, CredentialReferenceItem[]>
    counts: Record<string, number>
    deletable: boolean
}

export interface ProfileChange {
    email?: string
    avatar_png?: string
}

export interface User {
    id: number
    username: string
    email: string
    avatar_url?: string | null
}

export interface TokenPair {
    access_token: string
    refresh_token: string
    token_type: string
    expires_in: number
}

export interface LoginResponse {
    user: User
    token: TokenPair
}

export type NotifierLanguage = 'en' | 'zh'
export type NotifierType = 'webhook' | 'wecom' | 'feishu' | 'dingtalk' | 'discord' | 'slack' | 'telegram'

export interface Notifier {
    id: number
    name: string
    type: NotifierType
    url: string
    events: string[]
    enabled: boolean
    language: NotifierLanguage
    template_id?: number | null
    description?: string
    created_at: string
}

export type RepositoryWebhookProvider = 'github' | 'gitlab' | 'gitea' | 'forgejo'
export type RepositoryWebhookAuthMode = 'hmac' | 'gitlab_signing' | 'gitlab_token'

export interface RepositoryWebhook {
    id: string
    tracker_source_id: number
    tracker_name: string
    source_key: string
    provider: RepositoryWebhookProvider
    enabled: boolean
    auth_mode: RepositoryWebhookAuthMode
    secret_configured: boolean
    endpoint_url: string
    release_published: boolean
    workflow_success: boolean
    linked_source_ids: number[]
    branches: string[]
    workflows: string[]
    created_at: number
    updated_at: number
}

export interface RepositoryWebhookInput {
    tracker_source_id: number
    provider: RepositoryWebhookProvider
    enabled: boolean
    auth_mode: RepositoryWebhookAuthMode
    secret?: string
    release_published: boolean
    workflow_success: boolean
    linked_source_ids: number[]
    branches: string[]
    workflows: string[]
}

export interface RepositoryWebhookRefreshRequest {
    tracker_source_id: number
    source_key: string
    state: string
    reason: string
    due_at: number
    attempts: number
    source_fetch_run_id?: number | null
}

export interface RepositoryWebhookDelivery {
    id: number
    state: string
    reason: string
    duplicates: number
    received_at: number
    summary: Record<string, string>
    requests: RepositoryWebhookRefreshRequest[]
}

export interface SettingItem {
    key: string
    value: unknown
    description?: string
    updated_at?: string
}

export interface MetricsTokenStatus {
    configured: boolean
    token?: string
}

export interface ReleaseHistoryCleanupResponse {
    action: "release_history_cleanup"
    retention_count: number
    trackers_scanned: number
    tracker_release_history_deleted: number
    tracker_release_history_sources_deleted: number
    source_release_history_deleted: number
    source_release_run_observations_deleted: number
    sqlite_optimize_performed: boolean
    wal_checkpoint_performed: boolean
    vacuum_performed: boolean
}

export interface SnapshotHistoryCleanupResponse {
    action: "snapshot_history_cleanup"
    retention_count: number
    executors_scanned: number
    executors_pruned: number
    snapshots_deleted: number
}

export interface SecurityKeyInventory {
    credentials_token: number
    credentials_secrets: number
    oauth_provider_client_secret: number
    deployment_environment_secrets: number
}

export interface SecurityKeysStatus {
    jwt_secret: {
        configured: boolean
        fingerprint: string
        active_sessions: number
    }
    encryption_key: {
        configured: boolean
        fingerprint: string
        inventory: SecurityKeyInventory
        undecryptable_count: number
    }
}

export interface RotateSecurityKeyRequest {
    value?: string | null
    generate: boolean
}

export interface RotateJwtSecretResponse {
    fingerprint: string
    invalidated_sessions: number
    requires_reauth: boolean
}

export interface RotateEncryptionKeyResponse {
    fingerprint: string
    inventory: SecurityKeyInventory
    rotated: SecurityKeyInventory
    plaintext_reencrypted: number
    undecryptable_count: number
}

export interface PaginatedResponse<T> {
    items: T[]
    total: number
    skip?: number
    limit?: number
}

export type DeploymentEnvironmentType = 'docker' | 'podman' | 'kubernetes' | 'portainer' | 'ssh'
export type ExecutorUpdateMode = 'manual' | 'maintenance_window' | 'immediate'
export type ImageSelectionMode = 'replace_tag_on_current_image' | 'use_tracker_image_and_tag'
export type ImageReferenceMode = 'digest' | 'tag'
export type SupportedExecutorTargetMode = 'container' | 'portainer_stack' | 'docker_compose' | 'kubernetes_workload' | 'helm_release' | 'ssh_compose'
export type ExecutorTargetMode = SupportedExecutorTargetMode

export interface ExecutorTargetRefBase {
    mode?: ExecutorTargetMode
    container_id?: string
    container_name?: string
    namespace?: string
    kind?: string
    name?: string
    container?: string
    [key: string]: unknown
}

export interface ContainerExecutorTargetRef extends ExecutorTargetRefBase {
    mode?: 'container'
}

export interface KubernetesExecutorTargetRef extends ExecutorTargetRefBase {
    mode?: 'kubernetes_workload'
    allow_never_pull_override?: boolean
    namespace?: string
    kind?: string
    name?: string
    container?: string
    services?: Array<{
        service: string
        image?: string | null
    }>
    service_count?: number
}

export interface HelmReleaseExecutorTargetRef extends ExecutorTargetRefBase {
    mode: 'helm_release'
    namespace: string
    release_name: string
    chart_name?: string | null
    chart_version?: string | null
    app_version?: string | null
    workloads?: Array<{
        kind?: string
        name?: string
    }>
    service_count?: number
}

export interface PortainerStackExecutorTargetRef extends ExecutorTargetRefBase {
    mode: 'portainer_stack'
    endpoint_id: number
    stack_id: number
    stack_name: string
    stack_type: string
    entrypoint?: string
    project_path?: string
    services?: Array<{
        service: string
        image?: string | null
    }>
    service_count?: number
}

export interface DockerComposeExecutorTargetRef extends ExecutorTargetRefBase {
    mode: 'docker_compose'
    project: string
    working_dir?: string | null
    config_files?: string[]
    services?: Array<{
        service: string
        image?: string | null
        replica_count?: number
    }>
    service_count?: number
}

export interface SSHComposeExecutorTargetRef extends ExecutorTargetRefBase {
    mode: 'ssh_compose'
    discovery_id?: string | null
    project: string
    working_dir: string
    config_files: string[]
    env_files: string[]
    profiles: string[]
    tool: 'docker_compose' | 'docker-compose' | 'podman_compose' | 'podman-compose'
    write_strategy: 'source' | 'override'
    services?: Array<{service: string; image?: string | null}>
}
export type ExecutorTargetRef =
    | SSHComposeExecutorTargetRef
    | ContainerExecutorTargetRef
    | KubernetesExecutorTargetRef
    | HelmReleaseExecutorTargetRef
    | PortainerStackExecutorTargetRef
    | DockerComposeExecutorTargetRef

export interface ExecutorServiceBinding {
    service: string
    tracker_source_id: number
    channel_name: string
}

export interface MaintenanceWindowConfig {
    timezone: string
    days_of_week: number[]
    start_time: string
    end_time: string
}

export interface DeploymentEnvironment {
    id: number
    name: string
    type: DeploymentEnvironmentType
    enabled: boolean
    config: Record<string, unknown>
    credential_id?: number | null
    credential_name?: string | null
    credential_type?: CredentialType | null
    uses_credentials?: boolean
    has_inline_secrets?: boolean
    proxy_dependents?: Array<{id: number; name: string}>
    host_key_fingerprint?: string
    secrets: Record<string, unknown>
    endpoint?: string | null
    description?: string | null
}

export interface RuntimeTargetDiscoveryItem {
    deployment_environment_type: DeploymentEnvironmentType
    name: string
    target_ref: ExecutorTargetRef
    image?: string | null
}

export interface PortainerEndpointDiscoveryItem {
    id: number
    name: string
    type?: string | null
    status?: string | null
}

export interface ExecutorStatus {
    id?: number | null
    executor_id: number
    last_run_at?: string | null
    last_result?: 'success' | 'failed' | 'skipped' | 'health_checking' | null
    last_error?: string | null
    last_version?: string | null
    updated_at?: string
}

export type ExecutorRunHistoryStatus = 'queued' | 'running' | 'health_checking' | 'success' | 'failed' | 'skipped'

export interface ExecutorRunServiceDiagnostic {
    service: string
    status: ExecutorRunHistoryStatus
    from_version?: string | null
    to_version?: string | null
    message?: string | null
}

export interface ExecutorRunDiagnostics {
    kind: 'docker_compose' | 'podman_compose' | 'portainer_stack' | 'kubernetes_workload' | string
    summary: {
        updated_count: number
        skipped_count: number
        failed_count: number
        group_message: string | null
    }
    services: ExecutorRunServiceDiagnostic[]
    /** Health check outcome payload attached when post-update checks ran. */
    health_check?: Record<string, unknown> | null
    initial_readiness_failure?: Record<string, unknown> | null
    /** Read-only follow-up evidence; never replaces the original health check. */
    health_recheck?: Record<string, unknown> | null
    health_rechecks?: Array<Record<string, unknown>>
    /** Recovery outcome persisted on manual rollback runs. */
    recovery_outcome?: RecoveryOutcome | null
    /** Underlying adapter error when recovery_outcome is not 'succeeded'. */
    recovery_error?: string | null
    /** Rollback runs carry ``manual_rollback`` here. */
    run_trigger?: string | null
}

export interface ExecutorRunHistory {
    id?: number | null
    executor_id: number
    started_at: string
    finished_at?: string | null
    status: ExecutorRunHistoryStatus
    from_version?: string | null
    to_version?: string | null
    message?: string | null
    diagnostics: ExecutorRunDiagnostics | null
    created_at?: string
}

export interface ExecutorConfig {
    compose_ownership?: "verified" | "verification_required" | "conflict" | "recovery_required" | null
    id?: number | null
    name: string
    deployment_environment_type: DeploymentEnvironmentType
    deployment_environment_id: number
    tracker_name: string
    tracker_source_id?: number | null
    channel_name?: string | null
    enabled: boolean
    update_mode: ExecutorUpdateMode
    auto_update_policy?: "all" | "minor" | "patch"
    image_selection_mode?: ImageSelectionMode | null
    image_reference_mode?: ImageReferenceMode | null
    target_ref: ExecutorTargetRef
    service_bindings?: ExecutorServiceBinding[]
    maintenance_window?: MaintenanceWindowConfig | null
    description?: string | null
    health_check?: HealthCheckProfile | null
    invalid_config_error?: string | null
    current_image?: string | null
    current_images?: Record<string, string | null>
}

// -----------------------------------------------------------------
// Health Check Profile
// -----------------------------------------------------------------

export type HealthCheckStrategy = 'none' | 'runtime_native' | 'manual_http' | 'manual_tcp' | 'http' | 'tcp' | 'helm_status'

export type HealthCheckFailurePolicy =
    | 'mark_failed'
    | 'mark_degraded'

export interface HealthCheckHttpConfig {
    path: string
    host?: string | null
    port?: number | null
    scheme?: 'http' | 'https'
    method?: 'GET' | 'HEAD'
    expected_status_codes?: number[] | null
    expected_body_regex?: string | null
    headers?: Record<string, string>
    tls_skip_verify?: boolean
}

export interface HealthCheckTcpConfig {
    host?: string | null
    port: number
}

export interface HealthCheckProfile {
    notify_result?: boolean
    readiness_enabled?: boolean
    use_system_readiness_defaults?: boolean
    readiness_timeout_seconds?: number
    readiness_interval_seconds?: number
    readiness_attempt_timeout_seconds?: number
    readiness_stable_seconds?: number
    strategy: HealthCheckStrategy
    use_default_strategy?: boolean
    grace_period_seconds?: number
    attempt_timeout_seconds?: number
    interval_seconds?: number
    probe_window_seconds?: number
    failure_policy: HealthCheckFailurePolicy
    services?: string[] | null
    http?: HealthCheckHttpConfig | null
    tcp?: HealthCheckTcpConfig | null
}

// -----------------------------------------------------------------
// Snapshot history + rollback
// -----------------------------------------------------------------

export type SnapshotTrigger = 'pre_update' | 'manual' | 'pre_rollback'

export type RecoveryOutcome =
    | 'succeeded'
    | 'failed'
    | 'not_supported'
    | 'no_snapshot'
    | 'invalid_snapshot'
    | 'timeout'

export type WorkloadRecoveryScope = 'container_images' | 'workload_spec'
export type RecoveryScope = WorkloadRecoveryScope | 'container_configuration' | 'compose_configuration'
    | 'stack_configuration' | 'helm_configuration' | 'ssh_files' | 'ssh_services'

export interface SnapshotListItem {
    id: number
    created_at: string
    trigger: SnapshotTrigger
    image_at_capture: string | null
    executor_run_id: number | null
    unredacted_persisted: boolean
    integrity_status?: "verified" | "invalid" | "legacy_unverified"
    integrity_error?: string | null
    note?: string
    recovery_scope?: RecoveryScope
    services?: Record<string, string>
    image_digests?: Record<string, string>
    project?: string
    stack_name?: string
    namespace?: string
    kind?: string
    name?: string
    release_name?: string
    app_version?: string
    chart_name?: string
    chart_digest?: string
    chart_version?: string
    revision?: number
    recovery_task_id?: number
    recovery_blocker?: 'invalid' | 'legacy_unverified' | 'missing_evidence' | 'busy'
    locked: boolean
}

export interface SnapshotDetail extends SnapshotListItem {
    snapshot_data?: Record<string, unknown>
}

export interface PaginatedSnapshots {
    items: SnapshotListItem[]
    total: number
    page: number
    page_size: number
}

export interface DeleteSnapshotResponse {
    message: string
    deleted: number
}

export interface LockSnapshotResponse {
    message: string
    locked: boolean
}

export interface RollbackRequest {
    snapshot_id?: number | null
    recovery_scope?: WorkloadRecoveryScope
    review_fingerprint?: string
}

export interface ExecutorConfigurationPreview {
    mutation_performed: false
    checked_at: string
    comparison_error: "no_deployable_version" | "runtime_inspection_failed" | null
    configuration_diff: {
        pins_observed_addresses?: boolean
        scope: string
        lines: { operation: "-" | "+"; path: string; value: string; redacted: boolean }[]
        truncated: boolean
    } | null
}

export interface RecoveryConfigurationDiff {
    pins_observed_addresses?: boolean
    scope: RecoveryScope | 'helm_revision'
    lines: { operation: "-" | "+"; path: string; value: string; redacted: boolean }[]
    truncated: boolean
    current_missing: boolean
    review_fingerprint: string | null
}
export interface RollbackPreview {
    snapshot_id: number | null
    image_at_capture: string | null
    integrity_status: "verified" | "invalid" | "legacy_unverified" | null
    snapshot_valid: boolean
    validation_error: string | null
    mutation_performed: false
    configuration_diff?: RecoveryConfigurationDiff | null
}

export interface RollbackResponse {
    run: ExecutorRunHistory
    recovery_outcome: RecoveryOutcome
    recovery_error?: string | null
}

export interface ExecutorListItem extends ExecutorConfig {
    deployment_environment_name?: string | null
    last_target_match_at?: number
    runtime_check?: { checked_at: number; outcome: string; running_only?: boolean; stale?: boolean; failures?: number; services?: string[] | null; reason?: string }
    status?: ExecutorStatus | null
}

export interface ExecutorDetail {
    id: number
    name: string
    deployment_environment_type: DeploymentEnvironmentType
    tracker_name: string
    enabled: boolean
    update_mode: ExecutorUpdateMode
    auto_update_policy?: "all" | "minor" | "patch"
    image_selection_mode?: ImageSelectionMode | null
    image_reference_mode?: ImageReferenceMode | null
    deployment_environment_id: number
    deployment_environment_name?: string | null
    last_target_match_at?: number
    runtime_check?: ExecutorListItem["runtime_check"]
    status?: ExecutorStatus | null
    latest_run?: ExecutorRunHistory | null
}

export interface ExecutorRunResponse {
    status: 'queued'
    run_id: number
}

// Request Types
export type CreateTrackerRequest = Omit<AggregateTracker, 'id' | 'status' | 'created_at' | 'updated_at' | 'channels' | 'sources' | 'primary_changelog_source_key'> & {
    primary_changelog_source_key: string
    channels: ReleaseChannelInput[]
    sources: Array<{
        id?: number | null
        source_key: string
        source_type: string
        enabled: boolean
        credential_name?: string
        source_config: Record<string, unknown>
        release_channels: ReleaseChannelInput[]
        source_rank: number
    }>
}
export type UpdateTrackerRequest = CreateTrackerRequest

export interface CreateCredentialRequest {
    name: string
    type: CredentialType
    token?: string
    secrets?: Record<string, unknown>
    description?: string | null
}
export type UpdateCredentialRequest = Partial<Omit<CreateCredentialRequest, 'name'>>

export interface AuthLoginRequest {
    username?: string
    email?: string
    password?: string
}

export interface AuthRegisterRequest {
    username: string
    email: string
    password: string
    code?: string
}

export interface ChangePasswordRequest {
    old_password?: string
    new_password: string
}

export interface UpdateSettingRequest {
    key: string
    value: unknown
}

export type CreateExecutorRequest = ExecutorConfig
export type UpdateExecutorRequest = Partial<ExecutorConfig>

export interface CreateDeploymentEnvironmentRequest {
    name: string
    type: DeploymentEnvironmentType
    enabled?: boolean
    config: Record<string, unknown>
    credential_id?: number | null
    secrets: Record<string, unknown>
    description?: string | null
}

export type UpdateDeploymentEnvironmentRequest = Partial<CreateDeploymentEnvironmentRequest>
