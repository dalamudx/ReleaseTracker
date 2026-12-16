import axios, { type AxiosError, type InternalAxiosRequestConfig } from 'axios'
import type { QueueTask, TaskReceipt } from "./task-types"
import { appPath } from "@/lib/base-path"
import { getCsrfToken, withSessionLock } from "@/lib/browser-session"
import type { SetupData } from "@/types/auth"
import type {
    AggregateTracker,
    SelectionDiagnostics,
    ReleaseStats,
    ApiCredential,
    RepositoryDirectory,
    CredentialReferencesResponse,
    Notifier,
    RepositoryWebhook,
    RepositoryWebhookInput,
    RepositoryWebhookDelivery,
    SettingItem,
    PaginatedResponse,
    User,
    CreateTrackerRequest,
    UpdateTrackerRequest,
    CreateCredentialRequest,
    UpdateCredentialRequest,
    AuthLoginRequest,
    AuthRegisterRequest,
    ProfileChange,
    ChangePasswordRequest,
    UpdateSettingRequest,
    DeploymentEnvironment,
    RuntimeTargetDiscoveryItem,
    PortainerEndpointDiscoveryItem,
    ExecutorListItem,
    ExecutorConfig,
    ExecutorDetail,
    ExecutorRunHistory,
    ExecutorRunResponse,
    CreateExecutorRequest,
    UpdateExecutorRequest,
    CreateDeploymentEnvironmentRequest,
    UpdateDeploymentEnvironmentRequest,
    PaginatedSnapshots,
    WorkloadRecoveryScope,
    SnapshotDetail,
    DeleteSnapshotResponse,
    LockSnapshotResponse,
    RollbackRequest,
    RollbackResponse,
    RollbackPreview,
    ReleaseHistoryItem,
    ReleaseHistoryParams,
    LatestCurrentReleaseSummary,
    TrackerCurrentView,
    TrackerReleaseHistoryResponse,
    MetricsTokenStatus,
    SecurityKeysStatus,
    RotateSecurityKeyRequest,
    RotateJwtSecretResponse,
    RotateEncryptionKeyResponse,
    ReleaseHistoryCleanupResponse,
    SnapshotHistoryCleanupResponse,
    TrackerStatus,
} from "./types"

const API_BASE = appPath("")

export const apiClient = axios.create({
    baseURL: API_BASE,
    withCredentials: true,
    headers: {
        'Content-Type': 'application/json',
    },
})

const AUTH_REDIRECT_HEADER = 'x-auth-skip-redirect'
const AUTH_REFRESH_ENDPOINT = '/api/auth/browser/refresh'
const AUTH_REDIRECT_EXCLUDED_PATHS = new Set([
    appPath('/api/auth/login'),
    appPath('/api/auth/browser/login'),
    appPath('/api/auth/setup'),
    appPath('/api/auth/setup/status'),
    appPath('/api/auth/browser/migrate'),
    appPath('/api/auth/register'),
])
const AUTH_REFRESH_EXCLUDED_PATHS = new Set([
    appPath('/api/auth/login'),
    appPath('/api/auth/browser/login'),
    appPath('/api/auth/setup'),
    appPath('/api/auth/setup/status'),
    appPath('/api/auth/browser/migrate'),
    appPath('/api/auth/logout'),
    appPath('/api/auth/browser/logout'),
    appPath('/api/auth/browser/refresh'),
    appPath('/api/auth/refresh'),
])

type RetryableRequestConfig = InternalAxiosRequestConfig & {
    __isRetry?: boolean
    __sessionVersion?: number
    __refreshVersion?: number
}

export const SESSION_EXPIRED = 'releasetracker:session-expired'
let sessionVersion = 0
let refreshVersion = 0
let refreshPromise: Promise<void> | null = null
let migrationPromise: Promise<void> | null = null

function shouldSkipAuthRedirect(error: AxiosError): boolean {
    const headerValue = error.config?.headers?.[AUTH_REDIRECT_HEADER]
    return headerValue === 'true' || headerValue === true
}

function resolveRequestPath(error: AxiosError): string | null {
    const requestUrl = error.config?.url
    if (!requestUrl) {
        return null
    }

    const path = requestUrl.split('?')[0]
    if (path.startsWith('/')) {
        return appPath(path)
    }

    try {
        return new URL(path, window.location.origin).pathname
    } catch {
        return path
    }
}

function shouldRedirectOnUnauthorized(error: AxiosError): boolean {
    if (error.response?.status !== 401) {
        return false
    }
    if (shouldSkipAuthRedirect(error)) {
        return false
    }

    const requestPath = resolveRequestPath(error)
    if (!requestPath) {
        return false
    }

    if (AUTH_REDIRECT_EXCLUDED_PATHS.has(requestPath)) {
        return false
    }

    return true
}

function shouldAttemptTokenRefresh(error: AxiosError): boolean {
    if (error.response?.status !== 401) {
        return false
    }

    const requestPath = resolveRequestPath(error)
    if (!requestPath) {
        return false
    }

    return !AUTH_REFRESH_EXCLUDED_PATHS.has(requestPath)
}

export function clearAuthStorage(): void {
    sessionVersion++
    localStorage.removeItem('token')
    localStorage.removeItem('refresh_token')
    localStorage.removeItem('user')
}


function handleTerminalUnauthorized(error: AxiosError): void {
    if (!shouldRedirectOnUnauthorized(error)) return
    clearAuthStorage()
    window.dispatchEvent(new Event(SESSION_EXPIRED))
}

async function refreshAccessToken(): Promise<void> {
    const previousCsrf = getCsrfToken()
    if (!previousCsrf) throw new Error('Missing browser session')
    if (!refreshPromise) {
        refreshPromise = withSessionLock(async () => {
            if (getCsrfToken() !== previousCsrf) return // Another tab already rotated.
            try {
                await apiClient.post(AUTH_REFRESH_ENDPOINT, undefined, {
                    headers: { [AUTH_REDIRECT_HEADER]: 'true', 'X-ReleaseTracker-Browser': '1' },
                })
            } catch (error) {
                if (getCsrfToken() && getCsrfToken() !== previousCsrf) return
                throw error
            }
        }).then(() => { refreshVersion++ }).finally(() => { refreshPromise = null })
    }
    await refreshPromise
}

// HttpOnly session credentials are sent by the browser, never read by JS.
apiClient.interceptors.request.use((config: RetryableRequestConfig) => {
    config.__sessionVersion = sessionVersion
    config.__refreshVersion = refreshVersion
    if (!['get', 'head', 'options'].includes(config.method?.toLowerCase() ?? 'get')) {
        const csrf = getCsrfToken()
        if (csrf) config.headers['X-CSRF-Token'] = csrf
    }
    return config
})

// Response interceptor: handle 401 errors
apiClient.interceptors.response.use(
    (response) => response,
    async (error: AxiosError) => {
        const config = error.config as RetryableRequestConfig | undefined
        if (error.response?.status !== 401 || !config || config.__sessionVersion !== sessionVersion) throw error
        if (config.__isRetry || !shouldAttemptTokenRefresh(error)) {
            handleTerminalUnauthorized(error)
            throw error
        }

        // A late 401 may belong to a request sent before another request refreshed.
        if (config.__refreshVersion === refreshVersion) {
            try {
                await refreshAccessToken()
            } catch {
                if (config.__sessionVersion === sessionVersion) handleTerminalUnauthorized(error)
                throw error
            }
        }
        if (config.__sessionVersion !== sessionVersion) throw error
        config.__isRetry = true
        return apiClient.request(config)
    }
)

function normalizeReleaseHistoryItem(item: ReleaseHistoryItem): ReleaseHistoryItem {
    return {
        ...item,
        tracker_type: item.primary_source?.source_type ?? item.tracker_type,
    }
}

function normalizeLatestCurrentReleaseSummary(item: LatestCurrentReleaseSummary): LatestCurrentReleaseSummary {
    return {
        ...item,
        tracker_type: item.primary_source_type ?? item.primary_source?.source_type ?? item.tracker_type,
    }
}

export const api = {
    getTasks: (params?: { before?: number; state?: string; limit?: number }) => apiClient.get<QueueTask[]>("/api/tasks", { params }).then(res => res.data),
    // Same list endpoint with offset paging; the total arrives in X-Total-Count so the body stays a plain array.
    getTaskPage: (params: { category?: string; kind?: string; offset: number; limit: number; search?: string }, signal?: AbortSignal) => apiClient.get<QueueTask[]>("/api/tasks", { params: { ...params, include_total: true }, signal }).then(res => {
        const total = Number.parseInt(String(res.headers["x-total-count"] ?? ""), 10)
        return { items: res.data, total: Number.isFinite(total) ? total : params.offset + res.data.length }
    }),
    clearFinishedTasks: (readTasks?: Array<{ id: number; updated_at: number }>) => apiClient.post<{ cleared: number }>("/api/tasks/clear", readTasks === undefined ? undefined : { read_tasks: readTasks }).then(res => res.data),
    getTask: (id: number) => apiClient.get<QueueTask>(`/api/tasks/${id}`).then(res => res.data),
    getDeploymentPlan: (id: number, refresh = false) => apiClient.get<import("./task-types").DeploymentPlan>(`/api/tasks/${id}/deployment-plan`, refresh ? { params: { refresh: true } } : undefined).then(res => res.data),
    approveDeployment: (id: number, plan: { plan_id: number; fingerprint: string }) => apiClient.post<TaskReceipt>(`/api/tasks/${id}/approve`, { ...plan, plan_reviewed: true }).then(res => res.data),
    cancelTask: (id: number) => apiClient.post(`/api/tasks/${id}/cancel`).then(res => res.data),
    runTaskNow: (id: number) => apiClient.post<TaskReceipt>(`/api/tasks/${id}/run-now`).then(res => res.data),
    retryTask: (id: number) => apiClient.post<TaskReceipt>(`/api/tasks/${id}/retry`).then(res => res.data),
    recheckTask: (id: number) => apiClient.post<TaskReceipt>(`/api/tasks/${id}/recheck`).then(res => res.data),
    recheckBaseline: (id: number) => apiClient.post(`/api/tasks/${id}/baseline/recheck`).then(res => res.data),
    resolveTask: (id: number) => apiClient.post(`/api/tasks/${id}/resolve`, { remote_stopped: true, state_verified: true }).then(res => res.data),
    resolveFailure: (id: number, note: string) => apiClient.post(`/api/tasks/${id}/resolve-failure`, { note }).then(res => res.data),
    getStats: () => apiClient.get<ReleaseStats>('/api/stats').then(res => res.data),
    getTrackers: (params?: { skip?: number, limit?: number, search?: string, failed?: boolean }, signal?: AbortSignal) =>
        apiClient.get<{ items: AggregateTracker[], total: number }>('/api/trackers', { params, signal }).then(res => res.data),
    getLatestCurrentReleases: (limit?: number) => {
        const config = limit !== undefined ? { params: { limit } } : undefined
        const args: [string, ...unknown[]] = ['/api/releases/latest']
        if (config !== undefined) {
            args.push(config)
        }
        return apiClient.get<LatestCurrentReleaseSummary[]>(...args as [string]).then(res =>
            res.data.map(normalizeLatestCurrentReleaseSummary),
        )
    },
    getReleaseHistory: (params?: ReleaseHistoryParams, signal?: AbortSignal) =>
        apiClient.get<PaginatedResponse<ReleaseHistoryItem>>('/api/releases', { params, signal }).then(res => ({
            ...res.data,
            items: res.data.items.map(normalizeReleaseHistoryItem),
        })),

    // Trackers
    createTracker: (data: CreateTrackerRequest) => apiClient.post<AggregateTracker>('/api/trackers', data).then(res => res.data),
    updateTracker: (name: string, data: UpdateTrackerRequest) => apiClient.put<AggregateTracker>(`/api/trackers/${name}`, data).then(res => res.data),
    deleteTracker: (name: string) => apiClient.delete(`/api/trackers/${name}`).then(res => res.data),
    checkTracker: (name: string) => apiClient.post<TrackerStatus | TaskReceipt>(`/api/trackers/${name}/check`).then(res => res.data),
    getTracker: (name: string) => apiClient.get<AggregateTracker>(`/api/trackers/${name}`).then(res => res.data),
    getTrackerConfig: (name: string) => apiClient.get<AggregateTracker>(`/api/trackers/${name}/config`).then(res => res.data),
    getSelectionDiagnostics: (trackerName: string, params: { tracker_source_id: number; channel_key: string; offset: number; limit: number; search?: string }, signal?: AbortSignal) =>
        apiClient.get<SelectionDiagnostics>(`/api/trackers/${encodeURIComponent(trackerName)}/selection-diagnostics`, { params, signal }).then(res => res.data),
    getTrackerCurrentView: (trackerName: string) =>
        apiClient.get<TrackerCurrentView>(`/api/trackers/${trackerName}/current`).then(res => res.data),
    getTrackerReleaseHistory: (
        trackerName: string,
        params?: { skip?: number, limit?: number, search?: string, prerelease?: boolean },
    ) => apiClient.get<TrackerReleaseHistoryResponse>(`/api/trackers/${trackerName}/releases/history`, { params }).then(res => ({
        ...res.data,
        items: res.data.items.map(normalizeReleaseHistoryItem),
    })),

    // Credentials
    getRepositoryDirectory: (signal?: AbortSignal) =>
        apiClient.get<RepositoryDirectory>('/api/credentials/repositories', { signal }).then(res => res.data),
    getCredentials: (params?: { skip?: number, limit?: number }, signal?: AbortSignal) =>
        apiClient.get<{ items: ApiCredential[], total: number }>('/api/credentials', { params, signal }).then(res => res.data),
    getCredentialReferences: (id: number) => apiClient.get<CredentialReferencesResponse>(`/api/credentials/${id}/references`).then(res => res.data),
    createCredential: (data: CreateCredentialRequest) => apiClient.post<{ id: number }>('/api/credentials', data).then(res => res.data),
    updateCredential: (id: number, data: UpdateCredentialRequest) => apiClient.put(`/api/credentials/${id}`, data).then(res => res.data),
    deleteCredential: (id: number) => apiClient.delete(`/api/credentials/${id}`).then(res => res.data),

    // Notifiers
    getNotifiers: (params?: { skip?: number, limit?: number, search?: string }, signal?: AbortSignal) =>
        apiClient.get<PaginatedResponse<Notifier>>('/api/notifiers', { params, signal }).then(res => res.data),
    getNotifier: (id: number) => apiClient.get<Notifier>(`/api/notifiers/${id}`).then(res => res.data),
    createNotifier: (data: Partial<Notifier>) => apiClient.post<Notifier>('/api/notifiers', data).then(res => res.data),
    updateNotifier: (id: number, data: Partial<Notifier>) => apiClient.put<Notifier>(`/api/notifiers/${id}`, data).then(res => res.data),
    deleteNotifier: (id: number) => apiClient.delete(`/api/notifiers/${id}`).then(res => res.data),
    testNotifier: (id: number) => apiClient.post<boolean>(`/api/notifiers/${id}/test`).then(res => res.data),

    // Repository webhooks
    getRepositoryWebhooks: () => apiClient.get<RepositoryWebhook[]>('/api/webhooks/repositories').then(res => res.data),
    createRepositoryWebhook: (data: RepositoryWebhookInput) => apiClient.post<RepositoryWebhook>('/api/webhooks/repositories', data).then(res => res.data),
    updateRepositoryWebhook: (id: string, data: RepositoryWebhookInput) => apiClient.put<RepositoryWebhook>(`/api/webhooks/repositories/${id}`, data).then(res => res.data),
    deleteRepositoryWebhook: (id: string) => apiClient.delete(`/api/webhooks/repositories/${id}`),
    getRepositoryWebhookDeliveries: (id: string) => apiClient.get<RepositoryWebhookDelivery[]>(`/api/webhooks/repositories/${id}/deliveries`).then(res => res.data),

    // Auth
    login: (data: AuthLoginRequest) => apiClient.post<{user: User}>('/api/auth/browser/login', data, {headers:{'X-ReleaseTracker-Browser':'1'}}).then(res => res.data),
    setupStatus: () => apiClient.get<{ required: boolean; expired: boolean }>('/api/auth/setup/status').then(res => res.data),
    setup: (data: SetupData) => apiClient.post<{ user: User }>('/api/auth/setup', data, { headers: { 'X-ReleaseTracker-Browser': '1' } }).then(res => res.data),
    logout: () => apiClient.post('/api/auth/browser/logout', undefined, {headers:{'X-ReleaseTracker-Browser':'1'}}).then(res => res.data),
    migrateSession: () => {
        if (!migrationPromise) {
            migrationPromise = withSessionLock(async () => {
                const refresh = localStorage.getItem('refresh_token')
                clearAuthStorage()
                if (getCsrfToken()) return // Cookie sessions win over stale local credentials.
                if (refresh) await apiClient.post('/api/auth/browser/migrate', {refresh_token: refresh}, {headers:{'X-ReleaseTracker-Browser':'1', [AUTH_REDIRECT_HEADER]:'true'}})
            }).finally(() => { migrationPromise = null })
        }
        return migrationPromise
    },
    register: (data: AuthRegisterRequest) => apiClient.post('/api/auth/register', data).then(res => res.data),
    getCurrentUser: (options?: { suppressAuthRedirect?: boolean }) =>
        apiClient.get<User>('/api/auth/me', {
            headers: options?.suppressAuthRedirect ? { [AUTH_REDIRECT_HEADER]: 'true' } : undefined,
        }).then(res => res.data),
    updateProfile: (data: ProfileChange) => apiClient.patch<Pick<User, 'email' | 'avatar_url'>>('/api/auth/me', data).then(res => res.data),
    changePassword: (data: ChangePasswordRequest) => apiClient.post('/api/auth/change-password', data).then(res => res.data),

    // Settings
    getSettings: () => apiClient.get<SettingItem[]>('/api/settings').then(res => res.data),
    updateSetting: (data: UpdateSettingRequest) => apiClient.post<SettingItem>('/api/settings', data).then(res => res.data),
    deleteSetting: (key: string) => apiClient.delete(`/api/settings/${key}`).then(res => res.data),
    cleanupReleaseHistory: () => apiClient.post<ReleaseHistoryCleanupResponse>('/api/settings/actions/cleanup-release-history').then(res => res.data),
    cleanupSnapshotHistory: () => apiClient.post<SnapshotHistoryCleanupResponse>('/api/settings/actions/cleanup-snapshot-history').then(res => res.data),
    getMetricsTokenStatus: () => apiClient.get<MetricsTokenStatus>('/api/settings/metrics-token').then(res => res.data),
    setMetricsToken: (token: string) => apiClient.put<MetricsTokenStatus>('/api/settings/metrics-token', { token }).then(res => res.data),
    getSecurityKeys: () => apiClient.get<SecurityKeysStatus>('/api/settings/security-keys').then(res => res.data),
    rotateJwtSecret: (data: RotateSecurityKeyRequest) => apiClient.post<RotateJwtSecretResponse>('/api/settings/security-keys/jwt-secret', data).then(res => res.data),
    rotateEncryptionKey: (data: RotateSecurityKeyRequest) => apiClient.post<RotateEncryptionKeyResponse>('/api/settings/security-keys/encryption-key', data).then(res => res.data),

    // Deployment Environments
    discoverSSHCompose: (deploymentEnvironmentId: number, signal?: AbortSignal) =>
        apiClient.post<{items: Array<{id: string; engine: string; project: string; working_dir: string; config_files: string[]; env_files: string[]; profiles: string[]; tool: string | null; tool_choices: string[]; write_strategy: 'source' | 'override'; services: string[]; warnings: string[]; owner?: {executor_id: number; name: string} | null; ownership_verified?: boolean}>; tools: Array<{tool: string; engine: string; available: boolean; reason: string | null; alias_of?: string}>; warnings: string[]; truncated: boolean; read_only: boolean}>('/api/executors/ssh/compose/discover', {deployment_environment_id: deploymentEnvironmentId}, {signal}).then(res => res.data),
    analyzeSSHCompose: (data: Record<string, unknown>, signal?: AbortSignal) =>
        apiClient.post<{ tools: Array<{tool: string; available: boolean; reason: string | null}>; selected_tool: string | null; requires_tool_selection: boolean; services: Array<{service: string; image: string | null; expression: string | null; source: string; variable: string | null; write_file: string | null; safe_to_edit: boolean; warnings: string[]}> }>('/api/executors/ssh/compose/analyze', data, {signal}).then(res => res.data),
    discoverSSHHostKey: (data: Partial<DeploymentEnvironment>) =>
        apiClient.post<{ host_key: string; fingerprint: string; verified: boolean }>('/api/deployment-environments/ssh/host-key', data).then(res => res.data),
    testSSHConnection: (data: Partial<DeploymentEnvironment>) =>
        apiClient.post<{ success: boolean }>('/api/deployment-environments/ssh/test', data).then(res => res.data),
    getDeploymentEnvironments: (params?: { skip?: number, limit?: number, search?: string }, signal?: AbortSignal) =>
        apiClient.get<PaginatedResponse<DeploymentEnvironment>>('/api/deployment-environments', { params, signal }).then(res => res.data),
    getDeploymentEnvironment: (id: number) => apiClient.get<DeploymentEnvironment>(`/api/deployment-environments/${id}`).then(res => res.data),
    discoverKubernetesNamespaces: (data: Partial<DeploymentEnvironment>) =>
        apiClient.post<{ items: string[] }>('/api/deployment-environments/discover-kubernetes-namespaces', data).then(res => res.data),
    discoverPortainerEndpoints: (data: Partial<DeploymentEnvironment>) =>
        apiClient.post<{ items: PortainerEndpointDiscoveryItem[] }>('/api/deployment-environments/discover-portainer-endpoints', data).then(res => res.data),
    createDeploymentEnvironment: (data: CreateDeploymentEnvironmentRequest) => apiClient.post<{ message: string, id: number }>('/api/deployment-environments', data).then(res => res.data),
    updateDeploymentEnvironment: (id: number, data: UpdateDeploymentEnvironmentRequest) => apiClient.put<{ message: string, updated_at: string }>(`/api/deployment-environments/${id}`, data).then(res => res.data),
    deleteDeploymentEnvironment: (id: number) => apiClient.delete<{ message: string }>(`/api/deployment-environments/${id}`).then(res => res.data),

    getExecutors: (params?: { skip?: number, limit?: number, search?: string }, signal?: AbortSignal) =>
        apiClient.get<PaginatedResponse<ExecutorListItem>>('/api/executors', { params, signal }).then(res => res.data),
    getExecutor: (id: number) => apiClient.get<ExecutorDetail>(`/api/executors/${id}`).then(res => res.data),
    getExecutorConfig: (id: number) => apiClient.get<ExecutorConfig>(`/api/executors/${id}/config`).then(res => res.data),
    previewExecutorConfiguration: (configuration: Record<string, unknown>, executorId: number | null, signal?: AbortSignal) =>
        apiClient.post<import("./types").ExecutorConfigurationPreview>("/api/executors/configuration-preview", { executor_id: executorId, configuration }, { signal }).then(res => res.data),
    getExecutorHistory: (id: number, params?: { skip?: number, limit?: number, status?: 'success' | 'failed' | 'skipped', search?: string }, signal?: AbortSignal) =>
        apiClient.get<PaginatedResponse<ExecutorRunHistory>>(`/api/executors/${id}/history`, { params, signal }).then(res => res.data),
    clearExecutorHistory: (id: number) => apiClient.delete<{ message: string, deleted: number }>(`/api/executors/${id}/history`).then(res => res.data),
    discoverExecutorTargets: (deploymentEnvironmentId: number, params?: { namespace?: string }) =>
        apiClient.get<PaginatedResponse<RuntimeTargetDiscoveryItem>>(`/api/executors/deployment-environments/${deploymentEnvironmentId}/targets`, { params }).then(res => res.data),
    createExecutor: (data: CreateExecutorRequest) => apiClient.post('/api/executors', data).then(res => res.data),
    updateExecutor: (id: number, data: UpdateExecutorRequest) => apiClient.put(`/api/executors/${id}`, data).then(res => res.data),
    deleteExecutor: (id: number) => apiClient.delete(`/api/executors/${id}`).then(res => res.data),
    runExecutor: (id: number) => apiClient.post<ExecutorRunResponse | TaskReceipt>(`/api/executors/${id}/run`).then(res => res.data),

    recoverSSHCompose: (id: number, snapshotId: number, action: "restore_files" | "verify_and_unlock") =>
        apiClient.post<{status: string; lock_retained: boolean} | TaskReceipt>(`/api/executors/${id}/ssh/recover`, {snapshot_id: snapshotId, action, remote_commands_stopped: true}).then(res => res.data),

    // Snapshot history + rollback
    createExecutorSnapshot: (id: number, note: string) =>
        apiClient.post<{ id: number }>(`/api/executors/${id}/snapshots`, { note }).then(res => res.data),
    getExecutorSnapshots: (id: number, params?: { page?: number, page_size?: number }) =>
        apiClient.get<PaginatedSnapshots>(`/api/executors/${id}/snapshots`, { params }).then(res => res.data),
    getExecutorSnapshot: (executorId: number, snapshotId: number) =>
        apiClient.get<SnapshotDetail>(`/api/executors/${executorId}/snapshots/${snapshotId}`).then(res => res.data),
    deleteExecutorSnapshot: (executorId: number, snapshotId: number) =>
        apiClient.delete<DeleteSnapshotResponse>(`/api/executors/${executorId}/snapshots/${snapshotId}`).then(res => res.data),
    lockExecutorSnapshot: (executorId: number, snapshotId: number) =>
        apiClient.post<LockSnapshotResponse>(`/api/executors/${executorId}/snapshots/${snapshotId}/lock`).then(res => res.data),
    unlockExecutorSnapshot: (executorId: number, snapshotId: number) =>
        apiClient.post<LockSnapshotResponse>(`/api/executors/${executorId}/snapshots/${snapshotId}/unlock`).then(res => res.data),
    previewExecutorRollback: (id: number, snapshotId: number, recoveryScope?: WorkloadRecoveryScope) =>
        apiClient.post<RollbackPreview>(`/api/executors/${id}/rollback/preview`, {
            snapshot_id: snapshotId, include_diff: true, ...(recoveryScope && { recovery_scope: recoveryScope }),
        }).then(res => res.data),
    rollbackExecutor: (id: number, payload?: RollbackRequest) =>
        apiClient.post<RollbackResponse | TaskReceipt>(`/api/executors/${id}/rollback`, payload ?? {}).then(res => res.data),
}
