import { act, fireEvent, render, screen, waitFor } from "@testing-library/react"
import { MemoryRouter } from "react-router"
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { beforeEach, describe, expect, it, vi } from "vitest"

import type { ExecutorListItem, ExecutorTargetRef, RuntimeConnection, RuntimeType, TrackerStatus } from "@/api/types"
import { createRuntimeConnection } from "./factories"

const {
  deleteExecutorMock,
  getTaskMock,
  getExecutorMock,
  getExecutorsMock,
  getSettingsMock,
  getRuntimeConnectionsMock,
  getTrackersMock,
  runExecutorMock,
  tMock,
  toastErrorMock,
  toastLoadingMock,
  toastInfoMock,
  toastSuccessMock,
} = vi.hoisted(() => ({
  deleteExecutorMock: vi.fn(),
  getTaskMock: vi.fn(),
  getExecutorMock: vi.fn(),
  getExecutorsMock: vi.fn(),
  getSettingsMock: vi.fn(),
  getRuntimeConnectionsMock: vi.fn(),
  getTrackersMock: vi.fn(),
  runExecutorMock: vi.fn(),
  tMock: (key: string, options?: { count?: number; name?: string; operation?: string }) => key === "tasks.submitted" ? `${key}:${options?.name}:${options?.operation}` : options?.count == null ? key : `${key}:${options.count}`,
  toastErrorMock: vi.fn(),
  toastLoadingMock: vi.fn(() => "executor-run-toast"),
  toastSuccessMock: vi.fn(),
  toastInfoMock: vi.fn(),
}))

vi.mock("@/api/client", () => ({
  api: {
    deleteExecutor: deleteExecutorMock,
    getTask: getTaskMock,
    getExecutor: getExecutorMock,
    getExecutors: getExecutorsMock,
    getSettings: getSettingsMock,
    getRuntimeConnections: getRuntimeConnectionsMock,
    getTrackers: getTrackersMock,
    runExecutor: runExecutorMock,
  },
}))

vi.mock("sonner", () => ({
  toast: {
    error: toastErrorMock,
    loading: toastLoadingMock,
    info: toastInfoMock,
    success: toastSuccessMock,
  },
}))

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: tMock,
    i18n: { language: "en" },
  }),
}))

vi.mock("@/components/executors/ExecutorList", () => ({
  ExecutorList: ({
    executors,
    loading,
    onRun,
    onViewExecutionHistory,
    onSelect,
  }: {
    executors: ExecutorListItem[]
    loading: boolean
    onRun: (executorId: number) => void
    onViewExecutionHistory: (executorId: number) => void
    onSelect: (executorId: number) => void
  }) => (
    <div data-testid="executor-list" data-loading={String(loading)}>
      {executors.map((executor) => (
        <div key={executor.id}>
          <button type="button" onClick={() => executor.id && onSelect(executor.id)}>select executor {executor.id}</button>
          <button type="button" onClick={() => executor.id && onRun(executor.id)}>
            run executor {executor.id}
          </button>
          <button type="button" onClick={() => executor.id && onViewExecutionHistory(executor.id)}>
            history executor {executor.id}
          </button>
        </div>
      ))}
    </div>
  ),
}))

vi.mock("@/components/executors/ExecutorSnapshotsPanel", () => ({
  ExecutorSnapshotsPanel: ({ executor }: { executor: ExecutorListItem | null }) => (
    <div data-testid="executor-snapshots-panel">{executor?.name}</div>
  ),
}))

vi.mock("@/components/executors/ExecutorSheet", () => ({
  ExecutorSheet: () => null,
}))

vi.mock("@/components/executors/ExecutorExecutionHistoryPanel", () => ({
  ExecutorExecutionHistoryPanel: () => null,
}))

vi.mock("@/components/ui/select", () => ({
  Select: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
  SelectContent: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
  SelectItem: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
  SelectTrigger: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
  SelectValue: () => <span />,
}))

import ExecutorsPage from "@/pages/Executors"

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((promiseResolve, promiseReject) => {
    resolve = promiseResolve
    reject = promiseReject
  })

  return { promise, reject, resolve }
}

function createExecutor(overrides: Partial<ExecutorListItem> = {}): ExecutorListItem {
  return {
    id: overrides.id ?? 1,
    name: overrides.name ?? "release-api",
    runtime_type: overrides.runtime_type ?? "docker",
    runtime_connection_id: overrides.runtime_connection_id ?? 1,
    tracker_name: overrides.tracker_name ?? "release-tracker",
    tracker_source_id: overrides.tracker_source_id ?? 1,
    channel_name: overrides.channel_name ?? "stable",
    enabled: overrides.enabled ?? true,
    update_mode: overrides.update_mode ?? "manual",
    image_selection_mode: overrides.image_selection_mode ?? "replace_tag_on_current_image",
    image_reference_mode: overrides.image_reference_mode ?? "digest",
    target_ref: overrides.target_ref ?? {
      mode: "container",
      container_id: "abc123",
      container_name: "release-api",
    },
    maintenance_window: overrides.maintenance_window,
    description: overrides.description ?? null,
    runtime_connection_name: overrides.runtime_connection_name ?? "docker-prod",
    status: overrides.status ?? null,
  }
}


function createTracker(overrides: Partial<TrackerStatus> = {}): TrackerStatus {
  return {
    id: overrides.id ?? 1,
    name: overrides.name ?? "release-tracker",
    enabled: overrides.enabled ?? true,
    description: overrides.description ?? null,
    changelog_policy: overrides.changelog_policy,
    primary_changelog_source_key: overrides.primary_changelog_source_key ?? "image",
    sources: overrides.sources ?? [],
    interval: overrides.interval ?? 360,
    version_sort_mode: overrides.version_sort_mode ?? "published_at",
    fetch_limit: overrides.fetch_limit ?? 10,
    fetch_timeout: overrides.fetch_timeout ?? 15,
    fallback_tags: overrides.fallback_tags ?? false,
    github_fetch_mode: overrides.github_fetch_mode ?? "rest_first",
    channels: overrides.channels ?? [],
    status: overrides.status ?? {
      enabled_source_count: 0,
      error: null,
      last_check: null,
      last_version: null,
      source_count: 0,
      source_types: [],
    },
  }
}

function renderExecutorsPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <ExecutorsPage />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

describe("ExecutorsPage run flow", () => {
  it("opens the execution history sheet when an executor entry is selected", async () => {
    getExecutorsMock.mockResolvedValue({items:[createExecutor()],total:1})
    getRuntimeConnectionsMock.mockResolvedValue({items:[createRuntimeConnection()],total:1})
    getTrackersMock.mockResolvedValue({items:[createTracker()],total:1})
    getSettingsMock.mockResolvedValue([])
    renderExecutorsPage()
    fireEvent.click(await screen.findByRole("button",{name:"select executor 1"}))
    const dialog=await screen.findByRole("dialog")
    expect(dialog).toHaveTextContent("release-api")
    expect(screen.getByRole("tab",{name:"executors.history.title"})).toHaveAttribute("data-state","active")
    expect(runExecutorMock).not.toHaveBeenCalled()
    expect(deleteExecutorMock).not.toHaveBeenCalled()
  })

  it("deduplicates pending run clicks and allows retry after a failed submission", async () => {
    getExecutorsMock.mockResolvedValue({items: [createExecutor()], total: 1})
    getRuntimeConnectionsMock.mockResolvedValue({items: [createRuntimeConnection()], total: 1})
    getTrackersMock.mockResolvedValue({items: [createTracker()], total: 1})
    getSettingsMock.mockResolvedValue([])
    const request = deferred<{task_id: number; status: string}>()
    runExecutorMock.mockReturnValueOnce(request.promise).mockResolvedValue({task_id: 9, status: "queued"})
    renderExecutorsPage()
    const run = await screen.findByRole("button", {name: "run executor 1"})
    fireEvent.click(run)
    fireEvent.click(run)
    expect(runExecutorMock).toHaveBeenCalledTimes(1)
    await act(async () => request.reject(new Error("network unavailable")))
    await waitFor(() => expect(toastErrorMock).toHaveBeenCalled())
    fireEvent.click(run)
    await waitFor(() => expect(runExecutorMock).toHaveBeenCalledTimes(2))
  })
  it("offers edit and run actions from the selected history drawer", async () => {
    getExecutorsMock.mockResolvedValue({items: [createExecutor()], total: 1})
    getRuntimeConnectionsMock.mockResolvedValue({items: [createRuntimeConnection()], total: 1})
    getTrackersMock.mockResolvedValue({items: [createTracker()], total: 1})
    getSettingsMock.mockResolvedValue([])
    runExecutorMock.mockResolvedValue({task_id: 9, status: "queued"})
    renderExecutorsPage()
    fireEvent.click(await screen.findByRole("button", {name: "history executor 1"}))
    expect(screen.getByRole("button", {name: "common.edit"})).toBeEnabled()
    fireEvent.click(screen.getByRole("button", {name: "executors.actions.runNow"}))
    await waitFor(() => expect(runExecutorMock).toHaveBeenCalledWith(1))
  })

  it("identifies the executor and deployment operation in queued feedback", async () => {
    getExecutorsMock.mockResolvedValue({items: [createExecutor()], total: 1})
    getRuntimeConnectionsMock.mockResolvedValue({items: [createRuntimeConnection()], total: 1})
    getTrackersMock.mockResolvedValue({items: [createTracker()], total: 1})
    getSettingsMock.mockResolvedValue([])
    runExecutorMock.mockResolvedValue({task_id: 7, status: "queued"})
    renderExecutorsPage()
    fireEvent.click(await screen.findByRole("button", {name: "run executor 1"}))
    await waitFor(() => expect(toastInfoMock).toHaveBeenCalledWith("tasks.submitted:release-api:tasks.kind.deploy", {id: "executor-run-toast"}))
    expect(toastSuccessMock).not.toHaveBeenCalled()
  })
  beforeEach(() => {
    vi.useRealTimers()
    deleteExecutorMock.mockReset()
    getTaskMock.mockReset()
    getExecutorMock.mockReset()
    getExecutorsMock.mockReset()
    getSettingsMock.mockReset()
    getRuntimeConnectionsMock.mockReset()
    getTrackersMock.mockReset()
    runExecutorMock.mockReset()
    toastErrorMock.mockReset()
    toastLoadingMock.mockClear()
    toastInfoMock.mockClear()
    toastSuccessMock.mockReset()
  })

  it("does not flash prerequisite prompts while initial executor data is loading", async () => {
    const executorsRequest = deferred<{ items: ExecutorListItem[]; total: number }>()
    const runtimeConnectionsRequest = deferred<{ items: RuntimeConnection[]; total: number }>()
    const trackersRequest = deferred<{ items: TrackerStatus[]; total: number }>()
    const settingsRequest = deferred<[]>()
    getExecutorsMock.mockReturnValue(executorsRequest.promise)
    getRuntimeConnectionsMock.mockReturnValue(runtimeConnectionsRequest.promise)
    getTrackersMock.mockReturnValue(trackersRequest.promise)
    getSettingsMock.mockReturnValue(settingsRequest.promise)

    renderExecutorsPage()

    expect(screen.getByTestId("executor-list")).toHaveAttribute("data-loading", "true")
    expect(screen.queryByText("executors.prerequisites.both.title")).not.toBeInTheDocument()
    expect(screen.queryByText("executors.prerequisites.runtime.title")).not.toBeInTheDocument()
    expect(screen.queryByText("executors.prerequisites.tracker.title")).not.toBeInTheDocument()

    await act(async () => {
      executorsRequest.resolve({ items: [], total: 0 })
      await executorsRequest.promise
    })

    expect(screen.getByTestId("executor-list")).toHaveAttribute("data-loading", "false")
    expect(screen.queryByText("executors.prerequisites.both.title")).not.toBeInTheDocument()

    await act(async () => {
      runtimeConnectionsRequest.resolve({ items: [], total: 0 })
      trackersRequest.resolve({ items: [], total: 0 })
      settingsRequest.resolve([])
      await Promise.all([runtimeConnectionsRequest.promise, trackersRequest.promise, settingsRequest.promise])
    })

    expect(screen.getByText("executors.prerequisites.both.title")).toBeInTheDocument()
  })

  it("submits manual runs without switching the executor list into loading", async () => {
    const refreshRequest = deferred<{ items: ExecutorListItem[]; total: number }>()
    getExecutorsMock
      .mockResolvedValueOnce({ items: [createExecutor()], total: 1 })
      .mockReturnValue(refreshRequest.promise)
    getRuntimeConnectionsMock.mockResolvedValue({ items: [createRuntimeConnection()], total: 1 })
    getTrackersMock.mockResolvedValue({ items: [createTracker()], total: 1 })
    getSettingsMock.mockResolvedValue([])
    runExecutorMock.mockResolvedValue({ status: "queued", run_id: 101 })

    renderExecutorsPage()

    await waitFor(() => {
      expect(screen.getByTestId("executor-list")).toHaveAttribute("data-loading", "false")
    })

    fireEvent.click(screen.getByRole("button", { name: "run executor 1" }))

    expect(runExecutorMock).toHaveBeenCalledWith(1)
    expect(toastLoadingMock).toHaveBeenCalledWith("executors.toasts.runSubmitting")
    await act(async () => {
      await Promise.resolve()
    })

    expect(toastSuccessMock).toHaveBeenCalledWith("executors.toasts.runQueued", { id: "executor-run-toast" })
    expect(screen.getByTestId("executor-list")).toHaveAttribute("data-loading", "false")
    expect(getExecutorsMock).toHaveBeenCalledTimes(2)

    await act(async () => {
      refreshRequest.resolve({ items: [createExecutor()], total: 1 })
      await refreshRequest.promise
    })

    expect(screen.getByTestId("executor-list")).toHaveAttribute("data-loading", "false")
  })

  it("polls only the task receipt until completion and refreshes the list once", async () => {
    getExecutorsMock.mockResolvedValue({ items: [createExecutor()], total: 1 })
    getRuntimeConnectionsMock.mockResolvedValue({ items: [createRuntimeConnection()], total: 1 })
    getTrackersMock.mockResolvedValue({ items: [createTracker()], total: 1 })
    getSettingsMock.mockResolvedValue([])
    const oldPoll = deferred<{ state: string }>()
    runExecutorMock.mockResolvedValueOnce({ task_id: 7, status: "queued" }).mockResolvedValueOnce({ task_id: 8, status: "queued" })
    getTaskMock.mockResolvedValueOnce({ state: "running" }).mockReturnValueOnce(oldPoll.promise).mockResolvedValueOnce({ state: "succeeded" })
    renderExecutorsPage()
    const run = await screen.findByRole("button", { name: "run executor 1" })
    vi.useFakeTimers()
    try {
      await act(async () => { fireEvent.click(run) })
      await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
      expect(getTaskMock).toHaveBeenCalledWith(7)
      expect(getExecutorsMock).toHaveBeenCalledTimes(1)
      await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
      await act(async () => { fireEvent.click(run) })
      await act(async () => oldPoll.resolve({ state: "succeeded" }))
      expect(getExecutorsMock).toHaveBeenCalledTimes(1)
      await act(async () => { await vi.advanceTimersByTimeAsync(4000) })
      expect(getTaskMock.mock.calls).toEqual([[7], [7], [8]])
      expect(getExecutorsMock).toHaveBeenCalledTimes(2)
      expect(getExecutorMock).not.toHaveBeenCalled()
    } finally {
      vi.useRealTimers()
    }
  })

  it("refreshes a manual run when its asynchronous result becomes terminal", async () => {
    getExecutorsMock.mockResolvedValue({ items: [createExecutor()], total: 1 })
    getRuntimeConnectionsMock.mockResolvedValue({ items: [createRuntimeConnection()], total: 1 })
    getTrackersMock.mockResolvedValue({ items: [createTracker()], total: 1 })
    getSettingsMock.mockResolvedValue([])
    runExecutorMock.mockResolvedValue({ status: "queued", run_id: 101 })
    getExecutorMock
      .mockResolvedValueOnce({ latest_run: { id: 101, status: "running" } })
      .mockResolvedValueOnce({ latest_run: { id: 101, status: "success" } })

    renderExecutorsPage()
    await waitFor(() => {
      expect(screen.getByTestId("executor-list")).toHaveAttribute("data-loading", "false")
    })

    vi.useFakeTimers()
    try {
      fireEvent.click(screen.getByRole("button", { name: "run executor 1" }))
      await act(async () => {
        await Promise.resolve()
      })
      expect(getExecutorsMock).toHaveBeenCalledTimes(2)

      await act(async () => {
        await vi.advanceTimersByTimeAsync(2000)
      })
      expect(getExecutorMock).toHaveBeenCalledTimes(1)

      await act(async () => {
        await vi.advanceTimersByTimeAsync(2000)
      })
      expect(getExecutorMock).toHaveBeenCalledTimes(2)
      expect(getExecutorsMock).toHaveBeenCalledTimes(3)
    } finally {
      vi.useRealTimers()
    }
  })

  it("does not enqueue disabled executors when manually run", async () => {
    getExecutorsMock.mockResolvedValue({ items: [createExecutor({ enabled: false })], total: 1 })
    getRuntimeConnectionsMock.mockResolvedValue({ items: [createRuntimeConnection()], total: 1 })
    getTrackersMock.mockResolvedValue({ items: [createTracker()], total: 1 })
    getSettingsMock.mockResolvedValue([])

    renderExecutorsPage()

    await waitFor(() => {
      expect(screen.getByTestId("executor-list")).toHaveAttribute("data-loading", "false")
    })

    fireEvent.click(screen.getByRole("button", { name: "run executor 1" }))

    expect(runExecutorMock).not.toHaveBeenCalled()
    expect(toastLoadingMock).not.toHaveBeenCalled()
    expect(toastErrorMock).toHaveBeenCalledWith("executors.toasts.runDisabled")
    expect(toastSuccessMock).not.toHaveBeenCalledWith("executors.toasts.runQueued")
  })

  it.each(
    [
      {
        id: 1,
        name: "docker-container-executor",
        runtimeType: "docker",
        runtimeConnectionName: "docker-prod",
        targetRef: { mode: "container", container_id: "abc123", container_name: "docker-container-executor" },
      },
      {
        id: 2,
        name: "podman-container-executor",
        runtimeType: "podman",
        runtimeConnectionName: "podman-prod",
        targetRef: { mode: "container", container_id: "def456", container_name: "podman-container-executor" },
      },
      {
        id: 3,
        name: "docker-compose-executor",
        runtimeType: "docker",
        runtimeConnectionName: "docker-prod",
        targetRef: { mode: "docker_compose", project: "release-stack", services: [] },
      },
      {
        id: 4,
        name: "podman-compose-executor",
        runtimeType: "podman",
        runtimeConnectionName: "podman-prod",
        targetRef: { mode: "docker_compose", project: "podman-stack", services: [] },
      },
    ] satisfies Array<{
      id: number
      name: string
      runtimeType: Extract<RuntimeType, "docker" | "podman">
      runtimeConnectionName: string
      targetRef: ExecutorTargetRef
    }>,
  )("shows snapshot tab for destructive $name", async (caseData) => {
    getExecutorsMock.mockResolvedValue({
      items: [
        createExecutor({
          id: caseData.id,
          name: caseData.name,
          runtime_type: caseData.runtimeType,
          runtime_connection_id: caseData.id,
          runtime_connection_name: caseData.runtimeConnectionName,
          target_ref: caseData.targetRef,
        }),
      ],
      total: 1,
    })
    getRuntimeConnectionsMock.mockResolvedValue({
      items: [
        createRuntimeConnection({
          id: caseData.id,
          name: caseData.runtimeConnectionName,
          type: caseData.runtimeType,
        }),
      ],
      total: 1,
    })
    getTrackersMock.mockResolvedValue({ items: [createTracker()], total: 1 })
    getSettingsMock.mockResolvedValue([])

    renderExecutorsPage()

    await waitFor(() => {
      expect(screen.getByTestId("executor-list")).toHaveAttribute("data-loading", "false")
    })

    fireEvent.click(screen.getByRole("button", { name: `history executor ${caseData.id}` }))

    expect(screen.getByRole("tab", { name: "executors.snapshots.tab" })).toBeInTheDocument()
  })

  it.each(
    [
      {
        id: 5,
        name: "kubernetes-executor",
        runtimeType: "kubernetes",
        runtimeConnectionName: "k8s-prod",
        targetRef: { mode: "kubernetes_workload", namespace: "apps", kind: "Deployment", name: "api" },
      },
      {
        id: 6,
        name: "helm-executor",
        runtimeType: "kubernetes",
        runtimeConnectionName: "k8s-prod",
        targetRef: { mode: "helm_release", namespace: "apps", release_name: "certd" },
      },
      {
        id: 7,
        name: "portainer-stack-executor",
        runtimeType: "portainer",
        runtimeConnectionName: "portainer-prod",
        targetRef: {
          mode: "portainer_stack",
          endpoint_id: 2,
          stack_id: 11,
          stack_name: "release-stack",
          stack_type: "standalone",
        },
      },
    ] satisfies Array<{
      id: number
      name: string
      runtimeType: RuntimeType
      runtimeConnectionName: string
      targetRef: ExecutorTargetRef
    }>,
  )("hides snapshot tab for declarative $name", async (caseData) => {
    getExecutorsMock.mockResolvedValue({
      items: [
        createExecutor({
          id: caseData.id,
          name: caseData.name,
          runtime_type: caseData.runtimeType,
          runtime_connection_id: caseData.id,
          runtime_connection_name: caseData.runtimeConnectionName,
          target_ref: caseData.targetRef,
        }),
      ],
      total: 1,
    })
    getRuntimeConnectionsMock.mockResolvedValue({
      items: [
        createRuntimeConnection({
          id: caseData.id,
          name: caseData.runtimeConnectionName,
          type: caseData.runtimeType,
        }),
      ],
      total: 1,
    })
    getTrackersMock.mockResolvedValue({ items: [createTracker()], total: 1 })
    getSettingsMock.mockResolvedValue([])

    renderExecutorsPage()

    await waitFor(() => {
      expect(screen.getByTestId("executor-list")).toHaveAttribute("data-loading", "false")
    })

    fireEvent.click(screen.getByRole("button", { name: `history executor ${caseData.id}` }))

    expect(screen.queryByRole("tab", { name: "executors.snapshots.tab" })).not.toBeInTheDocument()
    expect(screen.queryByTestId("executor-snapshots-panel")).not.toBeInTheDocument()
  })
})
