import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react"
import { MemoryRouter } from "react-router"
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { beforeEach, describe, expect, it, vi } from "vitest"

import type { ExecutorListItem, ExecutorTargetRef, DeploymentEnvironment, DeploymentEnvironmentType, TrackerStatus } from "@/api/types"
import { createReleaseExecutor as createExecutor, createDeploymentEnvironment, createTracker } from "./factories"

const {
  deleteExecutorMock,
  getTaskMock,
  getExecutorMock,
  getExecutorsMock,
  getSettingsMock,
  getDeploymentEnvironmentsMock,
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
  getDeploymentEnvironmentsMock: vi.fn(),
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
    getDeploymentEnvironments: getDeploymentEnvironmentsMock,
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

function confirmRun() {
  fireEvent.click(within(screen.getByRole("alertdialog")).getByRole("button", { name: "executors.actions.runNow" }))
}
describe("ExecutorsPage run flow", () => {
  beforeEach(() => {
    vi.useRealTimers()
    deleteExecutorMock.mockReset()
    getTaskMock.mockReset()
    getExecutorMock.mockReset()
    getExecutorsMock.mockReset().mockResolvedValue({ items: [createExecutor()], total: 1 })
    getSettingsMock.mockReset().mockResolvedValue([])
    getDeploymentEnvironmentsMock.mockReset().mockResolvedValue({ items: [createDeploymentEnvironment()], total: 1 })
    getTrackersMock.mockReset().mockResolvedValue({ items: [createTracker({ name: "release-tracker" })], total: 1 })
    runExecutorMock.mockReset()
    toastErrorMock.mockReset()
    toastLoadingMock.mockClear()
    toastInfoMock.mockClear()
    toastSuccessMock.mockReset()
  })
  it("debounces search, keeps rows inert and ignores late responses", async () => {
    const stale = deferred<{ items: ExecutorListItem[]; total: number }>()
    getExecutorsMock.mockResolvedValueOnce({ items: [createExecutor()], total: 1 })
      .mockReturnValueOnce(stale.promise)
      .mockResolvedValueOnce({ items: [createExecutor({ id: 3 })], total: 1 })
    renderExecutorsPage()
    const previous = await screen.findByText("run executor 1")
    const input = screen.getByPlaceholderText("executors.searchPlaceholder")
    fireEvent.change(input, { target: { value: "n" } })
    fireEvent.change(input, { target: { value: "ng" } })
    expect(previous.closest("[inert]")).not.toBeNull()
    await waitFor(() => expect(getExecutorsMock).toHaveBeenCalledTimes(2))
    const [params, signal] = getExecutorsMock.mock.calls[1]
    expect(params).toMatchObject({ search: "ng", skip: 0 })
    expect(previous.closest("[inert]")).not.toBeNull()
    fireEvent.change(input, { target: { value: "nginx" } })
    const latest = await screen.findByText("run executor 3")
    expect(signal.aborted).toBe(true)
    await act(async () => {
      stale.resolve({ items: [createExecutor({ id: 2 })], total: 1 })
      await stale.promise
    })
    expect(latest).toBeInTheDocument()
    expect(latest.closest("[inert]")).toBeNull()
    expect(screen.queryByText("run executor 2")).not.toBeInTheDocument()
  })

  it("opens the execution history sheet when an executor entry is selected", async () => {
    renderExecutorsPage()
    fireEvent.click(await screen.findByRole("button",{name:"select executor 1"}))
    const dialog=await screen.findByRole("dialog")
    expect(dialog).toHaveTextContent("release-api")
    expect(screen.getByRole("tab",{name:"executors.history.title"})).toHaveAttribute("data-state","active")
    expect(runExecutorMock).not.toHaveBeenCalled()
    expect(deleteExecutorMock).not.toHaveBeenCalled()
  })

  it("does not submit or start polling when the run is cancelled", async () => {
    renderExecutorsPage()
    fireEvent.click(await screen.findByRole("button", { name: "run executor 1" }))
    expect(screen.getByRole("alertdialog")).toBeVisible()
    expect(runExecutorMock).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole("button", { name: "common.cancel" }))
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument()
    expect(runExecutorMock).not.toHaveBeenCalled()
    expect(toastLoadingMock).not.toHaveBeenCalled()
    expect(getTaskMock).not.toHaveBeenCalled()
  })
  it("deduplicates pending run clicks and allows retry after a failed submission", async () => {
    const request = deferred<{task_id: number; status: string}>()
    runExecutorMock.mockReturnValueOnce(request.promise).mockResolvedValue({task_id: 9, status: "queued"})
    renderExecutorsPage()
    const run = await screen.findByRole("button", {name: "run executor 1"})
    fireEvent.click(run)
    confirmRun()
    fireEvent.click(run)
    expect(runExecutorMock).toHaveBeenCalledTimes(1)
    await act(async () => request.reject(new Error("network unavailable")))
    await waitFor(() => expect(toastErrorMock).toHaveBeenCalled())
    fireEvent.click(run)
    confirmRun()
    await waitFor(() => expect(runExecutorMock).toHaveBeenCalledTimes(2))
  })
  it("offers edit and run actions from the selected history drawer", async () => {
    runExecutorMock.mockResolvedValue({task_id: 9, status: "queued"})
    renderExecutorsPage()
    fireEvent.click(await screen.findByRole("button", {name: "history executor 1"}))
    expect(screen.getByRole("button", {name: "common.edit"})).toBeEnabled()
    fireEvent.click(screen.getByRole("button", {name: "executors.actions.runNow"}))
    expect(runExecutorMock).not.toHaveBeenCalled()
    confirmRun()
    await waitFor(() => expect(runExecutorMock).toHaveBeenCalledWith(1))
  })

  it("identifies the executor and deployment operation in queued feedback", async () => {
    runExecutorMock.mockResolvedValue({task_id: 7, status: "queued"})
    renderExecutorsPage()
    fireEvent.click(await screen.findByRole("button", {name: "run executor 1"}))
    confirmRun()
    await waitFor(() => expect(toastInfoMock).toHaveBeenCalledWith("tasks.submitted:release-api:tasks.kind.deploy", {id: "executor-run-toast"}))
    expect(toastSuccessMock).not.toHaveBeenCalled()
  })

  it("does not flash prerequisite prompts while initial executor data is loading", async () => {
    const executorsRequest = deferred<{ items: ExecutorListItem[]; total: number }>()
    const deploymentEnvironmentsRequest = deferred<{ items: DeploymentEnvironment[]; total: number }>()
    const trackersRequest = deferred<{ items: TrackerStatus[]; total: number }>()
    const settingsRequest = deferred<[]>()
    getExecutorsMock.mockReturnValue(executorsRequest.promise)
    getDeploymentEnvironmentsMock.mockReturnValue(deploymentEnvironmentsRequest.promise)
    getTrackersMock.mockReturnValue(trackersRequest.promise)
    getSettingsMock.mockReturnValue(settingsRequest.promise)

    renderExecutorsPage()

    expect(screen.getByTestId("executor-list")).toHaveAttribute("data-loading", "true")
    expect(screen.queryByText("executors.prerequisites.both.title")).not.toBeInTheDocument()
    expect(screen.queryByText("executors.prerequisites.deploymentEnvironment.title")).not.toBeInTheDocument()
    expect(screen.queryByText("executors.prerequisites.tracker.title")).not.toBeInTheDocument()

    await act(async () => {
      executorsRequest.resolve({ items: [], total: 0 })
      await executorsRequest.promise
    })

    await waitFor(() => expect(screen.getByTestId("executor-list")).toHaveAttribute("data-loading", "false"))
    expect(screen.queryByText("executors.prerequisites.both.title")).not.toBeInTheDocument()

    await act(async () => {
      deploymentEnvironmentsRequest.resolve({ items: [], total: 0 })
      trackersRequest.resolve({ items: [], total: 0 })
      settingsRequest.resolve([])
      await Promise.all([deploymentEnvironmentsRequest.promise, trackersRequest.promise, settingsRequest.promise])
    })

    expect(await screen.findByText("executors.prerequisites.both.title")).toBeInTheDocument()
  })

  it("submits manual runs without switching the executor list into loading", async () => {
    const refreshRequest = deferred<{ items: ExecutorListItem[]; total: number }>()
    getExecutorsMock
      .mockResolvedValueOnce({ items: [createExecutor()], total: 1 })
      .mockReturnValue(refreshRequest.promise)
    runExecutorMock.mockResolvedValue({ status: "queued", run_id: 101 })

    renderExecutorsPage()

    await waitFor(() => {
      expect(screen.getByTestId("executor-list")).toHaveAttribute("data-loading", "false")
    })

    fireEvent.click(screen.getByRole("button", { name: "run executor 1" }))
    confirmRun()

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
    const oldPoll = deferred<{ state: string }>()
    runExecutorMock.mockResolvedValueOnce({ task_id: 7, status: "queued" }).mockResolvedValueOnce({ task_id: 8, status: "queued" })
    getTaskMock.mockResolvedValueOnce({ state: "running" }).mockReturnValueOnce(oldPoll.promise).mockResolvedValueOnce({ state: "succeeded" })
    renderExecutorsPage()
    const run = await screen.findByRole("button", { name: "run executor 1" })
    vi.useFakeTimers()
    try {
      fireEvent.click(run)
      await act(async () => { confirmRun() })
      await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
      expect(getTaskMock).toHaveBeenCalledWith(7)
      expect(getExecutorsMock).toHaveBeenCalledTimes(1)
      await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
      fireEvent.click(run)
      await act(async () => { confirmRun() })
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
      confirmRun()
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

  it.each([
    { runtime: "docker", target: { mode: "container", container_id: "abc123", container_name: "api" } },
    { runtime: "podman", target: { mode: "container", container_id: "def456", container_name: "worker" } },
    { runtime: "docker", target: { mode: "docker_compose", project: "release-stack", services: [] } },
    { runtime: "podman", target: { mode: "docker_compose", project: "podman-stack", services: [] } },
    { runtime: "kubernetes", target: { mode: "kubernetes_workload", namespace: "apps", kind: "Deployment", name: "api" } },
    { runtime: "kubernetes", target: { mode: "helm_release", namespace: "apps", release_name: "certd" } },
    { runtime: "portainer", target: { mode: "container", container_name: "proxy" } },
    { runtime: "portainer", target: {
      mode: "portainer_stack", endpoint_id: 2, stack_id: 11, stack_name: "release-stack", stack_type: "standalone",
    } },
    { runtime: "ssh", target: {
      mode: "ssh_compose", project: "web", working_dir: "/web", config_files: [], env_files: [], profiles: [],
      tool: "docker_compose", write_strategy: "source",
    } },
  ] satisfies Array<{ runtime: DeploymentEnvironmentType; target: ExecutorTargetRef }>)(
    "$runtime $target.mode: opens snapshot history",
    async ({ runtime, target }) => {
      const connection = createDeploymentEnvironment({ type: runtime, name: `${runtime}-prod` })
      const executor = createExecutor({ deployment_environment_type: runtime, deployment_environment_name: connection.name, target_ref: target })
      getExecutorsMock.mockResolvedValue({ items: [executor], total: 1 })
      getDeploymentEnvironmentsMock.mockResolvedValue({ items: [connection], total: 1 })
      renderExecutorsPage()
      await waitFor(() => expect(screen.getByTestId("executor-list")).toHaveAttribute("data-loading", "false"))
      fireEvent.click(screen.getByRole("button", { name: `history executor ${executor.id}` }))
      expect(screen.getByRole("dialog")).toBeInTheDocument()
      fireEvent.mouseDown(screen.getByRole("tab", { name: "executors.snapshots.tab" }), { button: 0 })
      expect(screen.getByTestId("executor-snapshots-panel")).toHaveTextContent(executor.name)
    },
  )
})
