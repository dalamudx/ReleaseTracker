/**
 * Centralized TanStack React Query hooks
 *
 * Wrap all API requests with useQuery/useMutation to provide:
 * - automatic caching to avoid repeated requests when switching pages
 * - background data revalidation when the window regains focus
 * - centralized loading/error state management
 */

import {
  keepPreviousData,
  useQuery,
  useMutation,
  useQueryClient,
  type UseQueryOptions,
} from "@tanstack/react-query"
import { api } from "@/api/client"
import { pollWhileAllowed } from "@/lib/query-policy"
import type {
  CreateTrackerRequest,
  UpdateTrackerRequest,
  CreateCredentialRequest,
  UpdateCredentialRequest,
  CreateDeploymentEnvironmentRequest,
  UpdateDeploymentEnvironmentRequest,
  CreateExecutorRequest,
  UpdateExecutorRequest,
  RepositoryWebhookInput,
  ReleaseHistoryParams,
  WorkloadRecoveryScope,
} from "@/api/types"

// ==================== Query Keys ====================

export const queryKeys = {
  // Dashboard
  stats: ["stats"] as const,
  latestCurrentReleases: ["releases", "latest-current"] as const,

  // Trackers
  trackers: (params?: { skip?: number; limit?: number; search?: string; failed?: boolean }) =>
    ["trackers", params] as const,
  tracker: (name: string) => ["trackers", name] as const,
  trackerConfig: (name: string) => ["trackers", name, "config"] as const,
  trackerCurrentView: (name: string) => ["trackers", name, "current-view"] as const,
  trackerReleaseHistory: (
    name: string,
    params?: {
      skip?: number
      limit?: number
      search?: string
      prerelease?: boolean
    }
  ) => ["trackers", name, "release-history", params] as const,

  // Releases
  releaseHistory: (params?: ReleaseHistoryParams) => ["releases", "history", params] as const,

  // Credentials
  credentials: (params?: { skip?: number; limit?: number }) =>
    ["credentials", params] as const,

  // Notifiers
  notifiers: (params?: { skip?: number; limit?: number; search?: string }) =>
    ["notifiers", params] as const,
  notifier: (id: number) => ["notifiers", id] as const,

  // Repository webhooks
  repositoryWebhooks: ["webhooks", "repositories"] as const,
  repositoryWebhookDeliveries: (id: string) => ["webhooks", "repositories", id, "deliveries"] as const,

  // Settings
  settings: ["settings"] as const,
  securityKeys: ["settings", "security-keys"] as const,
  metricsToken: ["settings", "metrics-token"] as const,

  // Deployment Environments
  deploymentEnvironments: (params?: { skip?: number; limit?: number; search?: string }) =>
    ["deployment-environments", params] as const,
  deploymentEnvironment: (id: number) => ["deployment-environments", id] as const,

  // Executors
  executors: (params?: { skip?: number; limit?: number; search?: string }) =>
    ["executors", params] as const,
  executor: (id: number) => ["executors", id] as const,
  executorHistory: (
    id: number,
    params?: {
      skip?: number
      limit?: number
      status?: "success" | "failed" | "skipped"
      search?: string
    }
  ) => ["executors", id, "history", params] as const,
  executorSnapshots: (id: number, params?: { page?: number; page_size?: number }) =>
    ["executors", id, "snapshots", params] as const,
}

// ==================== Dashboard ====================

export function useStats() {
  return useQuery({
    queryKey: queryKeys.stats,
    queryFn: () => api.getStats(),
    staleTime: 30_000,
    refetchInterval: pollWhileAllowed(60_000),
    refetchOnWindowFocus: true,
  })
}

export function useLatestCurrentReleases(limit: number = 6) {
  return useQuery({
    queryKey: [...queryKeys.latestCurrentReleases, limit],
    queryFn: () => api.getLatestCurrentReleases(limit),
    staleTime: 30_000,
    refetchInterval: pollWhileAllowed(60_000),
  })
}

// ==================== Trackers ====================

export function useTrackers(params?: { skip?: number; limit?: number; search?: string; failed?: boolean }, watchChecks = false) {
  return useQuery({
    queryKey: queryKeys.trackers(params),
    queryFn: ({ signal }) => api.getTrackers(params, signal),
    placeholderData: keepPreviousData,
    refetchInterval: query => watchChecks && query.state.data?.items.some(item => item.status.active_checks?.length)
      ? pollWhileAllowed(5_000)(query) : false,
    staleTime: 30_000,
  })
}

export function useTracker(name: string | null) {
  return useQuery({
    queryKey: queryKeys.tracker(name!),
    queryFn: () => api.getTracker(name!),
    enabled: !!name,
    staleTime: 30_000,
  })
}

export function useTrackerConfig(name: string | null) {
  return useQuery({
    queryKey: queryKeys.trackerConfig(name!),
    queryFn: () => api.getTrackerConfig(name!),
    enabled: !!name,
    staleTime: 30_000,
  })
}

export function useTrackerCurrentView(trackerName: string | null) {
  return useQuery({
    queryKey: queryKeys.trackerCurrentView(trackerName!),
    queryFn: () => api.getTrackerCurrentView(trackerName!),
    enabled: !!trackerName,
    staleTime: 30_000,
  })
}

export function useTrackerReleaseHistory(
  trackerName: string | null,
  params?: {
    skip?: number
    limit?: number
    search?: string
    prerelease?: boolean
  }
) {
  return useQuery({
    queryKey: queryKeys.trackerReleaseHistory(trackerName!, params),
    queryFn: () => api.getTrackerReleaseHistory(trackerName!, params),
    enabled: !!trackerName,
    staleTime: 30_000,
  })
}

export function useCreateTracker() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (data: CreateTrackerRequest) => api.createTracker(data),
    onSuccess: () => {
      // After creation succeeds, invalidate the Trackers list cache to force refetch
      queryClient.invalidateQueries({ queryKey: ["trackers"] })
      queryClient.invalidateQueries({ queryKey: queryKeys.stats })
    },
  })
}

export function useUpdateTracker() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: ({ name, data }: { name: string; data: UpdateTrackerRequest }) =>
      api.updateTracker(name, data),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["trackers"] })
    },
  })
}

export function useDeleteTracker() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (name: string) => api.deleteTracker(name),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["trackers"] })
      queryClient.invalidateQueries({ queryKey: queryKeys.stats })
    },
  })
}

export function useCheckTracker() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (name: string) => api.checkTracker(name),
    onSuccess: (result) => {
      // Show queue state immediately; completion also refreshes published releases.
      if ("task_id" in result) {
        void queryClient.invalidateQueries({ queryKey: ["tasks", "page"] })
        void queryClient.invalidateQueries({ queryKey: ["trackers"] })
        return
      }
      queryClient.invalidateQueries({ queryKey: ["trackers"] })
      queryClient.invalidateQueries({ queryKey: ["releases", "history"] })
      queryClient.invalidateQueries({ queryKey: queryKeys.latestCurrentReleases })
      queryClient.invalidateQueries({ queryKey: queryKeys.stats })
    },
  })
}

// ==================== Releases ====================

export function useReleaseHistory(params?: ReleaseHistoryParams) {
  return useQuery({
    queryKey: queryKeys.releaseHistory(params),
    queryFn: ({ signal }) => api.getReleaseHistory(params, signal),
    placeholderData: keepPreviousData,
    staleTime: 30_000,
  })
}

// ==================== Credentials ====================

export function useRepositoryDirectory(enabled = true) {
  return useQuery({
    queryKey: ["credentials", "repositories"],
    queryFn: ({ signal }) => api.getRepositoryDirectory(signal),
    enabled,
    staleTime: 0,
    retry: false,
  })
}

export function useCredentials(params?: { skip?: number; limit?: number }) {
  return useQuery({
    queryKey: queryKeys.credentials(params),
    queryFn: ({ signal }) => api.getCredentials(params, signal),
    placeholderData: keepPreviousData,
    staleTime: 60_000,
  })
}

export function useCreateCredential() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (data: CreateCredentialRequest) => api.createCredential(data),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["credentials"] })
    },
  })
}

export function useUpdateCredential() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: ({ id, data }: { id: number; data: UpdateCredentialRequest }) =>
      api.updateCredential(id, data),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["credentials"] })
    },
  })
}

export function useDeleteCredential() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.deleteCredential(id),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["credentials"] })
    },
  })
}

// ==================== Notifiers ====================

export function useNotifiers(params?: { skip?: number; limit?: number; search?: string }) {
  return useQuery({
    queryKey: queryKeys.notifiers(params),
    queryFn: ({ signal }) => api.getNotifiers(params, signal),
    placeholderData: keepPreviousData,
    staleTime: 60_000,
  })
}

export function useNotifier(id: number) {
  return useQuery({
    queryKey: queryKeys.notifier(id),
    queryFn: () => api.getNotifier(id),
    staleTime: 60_000,
  })
}

export function useCreateNotifier() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (data: Parameters<typeof api.createNotifier>[0]) =>
      api.createNotifier(data),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["notifiers"] })
    },
  })
}

export function useUpdateNotifier() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: ({
      id,
      data,
    }: {
      id: number
      data: Parameters<typeof api.updateNotifier>[1]
    }) => api.updateNotifier(id, data),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["notifiers"] })
    },
  })
}

export function useDeleteNotifier() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.deleteNotifier(id),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["notifiers"] })
    },
  })
}

export function useTestNotifier() {
  return useMutation({
    mutationFn: (id: number) => api.testNotifier(id),
  })
}

// ==================== Repository Webhooks ====================

export function useRepositoryWebhooks() {
  return useQuery({
    queryKey: queryKeys.repositoryWebhooks,
    queryFn: api.getRepositoryWebhooks,
    refetchInterval: pollWhileAllowed(15_000),
  })
}

export function useRepositoryWebhookDeliveries(id: string | null) {
  return useQuery({
    queryKey: queryKeys.repositoryWebhookDeliveries(id ?? ""),
    queryFn: () => api.getRepositoryWebhookDeliveries(id!),
    enabled: Boolean(id),
    refetchInterval: pollWhileAllowed(5_000),
  })
}

export function useCreateRepositoryWebhook() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (data: RepositoryWebhookInput) => api.createRepositoryWebhook(data),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: queryKeys.repositoryWebhooks }),
  })
}

export function useUpdateRepositoryWebhook() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: ({ id, data }: { id: string; data: RepositoryWebhookInput }) =>
      api.updateRepositoryWebhook(id, data),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: queryKeys.repositoryWebhooks }),
  })
}

export function useDeleteRepositoryWebhook() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: api.deleteRepositoryWebhook,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: queryKeys.repositoryWebhooks }),
  })
}

// ==================== Settings ====================

export function useSettings() {
  return useQuery({
    queryKey: queryKeys.settings,
    queryFn: () => api.getSettings(),
    staleTime: 120_000, // System settings change infrequently, so cache for 2 minutes
  })
}

export function useUpdateSetting() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (data: { key: string; value: unknown }) => api.updateSetting(data),
    onSuccess: (_result, variables) => {
      queryClient.invalidateQueries({ queryKey: queryKeys.settings })
      if (variables.key.startsWith("system.backup_")) void queryClient.invalidateQueries({ queryKey: ["instance-backups"] })
    },
  })
}

export function useCleanupReleaseHistory() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: () => api.cleanupReleaseHistory(),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: queryKeys.settings })
      queryClient.invalidateQueries({ queryKey: ["releases"] })
      queryClient.invalidateQueries({ queryKey: ["trackers"] })
      queryClient.invalidateQueries({ queryKey: queryKeys.latestCurrentReleases })
      queryClient.invalidateQueries({ queryKey: queryKeys.stats })
    },
  })
}

export function useCleanupSnapshotHistory() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: () => api.cleanupSnapshotHistory(),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: queryKeys.settings })
      queryClient.invalidateQueries({ queryKey: ["executors"] })
    },
  })
}

export function useMetricsTokenStatus() {
  return useQuery({
    queryKey: queryKeys.metricsToken,
    queryFn: () => api.getMetricsTokenStatus(),
    staleTime: 0,
    gcTime: 0,
  })
}

export function useSetMetricsToken() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (token: string) => api.setMetricsToken(token),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: queryKeys.metricsToken }),
  })
}

export function useSecurityKeys() {
  return useQuery({
    queryKey: queryKeys.securityKeys,
    queryFn: () => api.getSecurityKeys(),
    staleTime: 30_000,
  })
}

export function useRotateJwtSecret() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: api.rotateJwtSecret,
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: queryKeys.securityKeys })
    },
  })
}

export function useRotateEncryptionKey() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: api.rotateEncryptionKey,
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: queryKeys.securityKeys })
    },
  })
}

// ==================== Deployment Environments ====================

export function useDeploymentEnvironments(params?: {
  skip?: number
  limit?: number
  search?: string
}) {
  return useQuery({
    queryKey: queryKeys.deploymentEnvironments(params),
    queryFn: ({ signal }) => api.getDeploymentEnvironments(params, signal),
    placeholderData: keepPreviousData,
    staleTime: 60_000,
  })
}

export function useDeploymentEnvironment(id: number | null) {
  return useQuery({
    queryKey: queryKeys.deploymentEnvironment(id!),
    queryFn: () => api.getDeploymentEnvironment(id!),
    enabled: id !== null,
    staleTime: 60_000,
  })
}

export function useCreateDeploymentEnvironment() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (data: CreateDeploymentEnvironmentRequest) =>
      api.createDeploymentEnvironment(data),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["deployment-environments"] })
    },
  })
}

export function useUpdateDeploymentEnvironment() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: ({
      id,
      data,
    }: {
      id: number
      data: UpdateDeploymentEnvironmentRequest
    }) => api.updateDeploymentEnvironment(id, data),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["deployment-environments"] })
    },
  })
}

export function useDeleteDeploymentEnvironment() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.deleteDeploymentEnvironment(id),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["deployment-environments"] })
    },
  })
}

// ==================== Executors ====================

export function useExecutors(params?: { skip?: number; limit?: number; search?: string }) {
  return useQuery({
    queryKey: queryKeys.executors(params),
    queryFn: ({ signal }) => api.getExecutors(params, signal),
    placeholderData: keepPreviousData,
    staleTime: 30_000,
  })
}

export function useExecutor(id: number | null) {
  return useQuery({
    queryKey: queryKeys.executor(id!),
    queryFn: () => api.getExecutor(id!),
    enabled: id !== null,
    staleTime: 15_000,
    // Executors are stateful, so refresh every 5 seconds to track live status
    refetchInterval: pollWhileAllowed(5_000),
  })
}

export function useExecutorHistory(
  id: number | null,
  params?: {
    skip?: number
    limit?: number
    status?: "success" | "failed" | "skipped"
    search?: string
  }
) {
  return useQuery({
    queryKey: queryKeys.executorHistory(id!, params),
    queryFn: () => api.getExecutorHistory(id!, params),
    enabled: id !== null,
    staleTime: 15_000,
    refetchInterval: pollWhileAllowed(8_000),
  } as UseQueryOptions<Awaited<ReturnType<typeof api.getExecutorHistory>>>)
}

export function useCreateExecutor() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (data: CreateExecutorRequest) => api.createExecutor(data),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["executors"] })
      queryClient.invalidateQueries({ queryKey: queryKeys.stats })
    },
  })
}

export function useUpdateExecutor() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: ({ id, data }: { id: number; data: UpdateExecutorRequest }) =>
      api.updateExecutor(id, data),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["executors"] })
      queryClient.invalidateQueries({ queryKey: queryKeys.stats })
    },
  })
}

export function useDeleteExecutor() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.deleteExecutor(id),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["executors"] })
      queryClient.invalidateQueries({ queryKey: queryKeys.stats })
    },
  })
}

export function useRunExecutor() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.runExecutor(id),
    onSuccess: (_data, id) => {
      // After triggering a run, refresh executor detail and history
      queryClient.invalidateQueries({ queryKey: queryKeys.executor(id) })
    },
  })
}

export function useExecutorSnapshots(
  id: number | null,
  params?: { page?: number; page_size?: number }
) {
  return useQuery({
    queryKey: queryKeys.executorSnapshots(id!, params),
    queryFn: () => api.getExecutorSnapshots(id!, params),
    enabled: id !== null,
    staleTime: 15_000,
  })
}

export function useExecutorSnapshot(executorId: number, snapshotId: number) {
  return useQuery({
    queryKey: ["executors", executorId, "snapshots", snapshotId],
    queryFn: () => api.getExecutorSnapshot(executorId, snapshotId),
    staleTime: 0,
  })
}

export function useCreateExecutorSnapshot() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: ({ executorId, note }: { executorId: number; note: string }) =>
      api.createExecutorSnapshot(executorId, note),
    onSuccess: (_data, { executorId }) =>
      queryClient.invalidateQueries({ queryKey: ["executors", executorId, "snapshots"] }),
  })
}

export function useDeleteExecutorSnapshot() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: ({ executorId, snapshotId }: { executorId: number; snapshotId: number }) =>
      api.deleteExecutorSnapshot(executorId, snapshotId),
    onSuccess: (_data, { executorId }) =>
      queryClient.invalidateQueries({
        queryKey: ["executors", executorId, "snapshots"],
      }),
  })
}

export function useLockExecutorSnapshot() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: ({ executorId, snapshotId }: { executorId: number; snapshotId: number }) =>
      api.lockExecutorSnapshot(executorId, snapshotId),
    onSuccess: (_data, { executorId }) =>
      queryClient.invalidateQueries({
        queryKey: ["executors", executorId, "snapshots"],
      }),
  })
}

export function useUnlockExecutorSnapshot() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: ({ executorId, snapshotId }: { executorId: number; snapshotId: number }) =>
      api.unlockExecutorSnapshot(executorId, snapshotId),
    onSuccess: (_data, { executorId }) =>
      queryClient.invalidateQueries({
        queryKey: ["executors", executorId, "snapshots"],
      }),
  })
}

export function useExecutorRollbackPreview(executorId: number | null, snapshotId: number | null, recoveryScope?: WorkloadRecoveryScope) {
  return useQuery({
    // Refreshing executor history after submission must not start another preview.
    queryKey: ["rollback-preview", executorId, snapshotId, recoveryScope],
    gcTime: 0,
    queryFn: () => api.previewExecutorRollback(executorId!, snapshotId!, recoveryScope),
    enabled: executorId !== null && snapshotId !== null,
    staleTime: 0,
    retry: false,
  })
}

export function useRollbackExecutor() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: ({ executorId, snapshotId, reviewFingerprint, recoveryScope }: {
      executorId: number; snapshotId: number; reviewFingerprint: string; recoveryScope?: WorkloadRecoveryScope
    }) => api.rollbackExecutor(executorId, {
      snapshot_id: snapshotId, review_fingerprint: reviewFingerprint, ...(recoveryScope && { recovery_scope: recoveryScope }),
    }),
    onSuccess: (_data, { executorId }) => {
      queryClient.invalidateQueries({ queryKey: queryKeys.executor(executorId) })
    },
  })
}
