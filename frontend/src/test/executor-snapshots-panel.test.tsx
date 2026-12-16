import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react"
import { MemoryRouter } from "react-router"
import type { ReactElement } from "react"
import { beforeEach, describe, expect, it, vi } from "vitest"

import type { PaginatedSnapshots, SnapshotListItem } from "@/api/types"
import { createExecutor } from "./factories"

const {
  createExecutorSnapshotMock,
  getExecutorSnapshotMock,
  deleteExecutorSnapshotMock,
  getExecutorSnapshotsMock,
  lockExecutorSnapshotMock,
  unlockExecutorSnapshotMock,
  toastErrorMock,
  toastSuccessMock,
} = vi.hoisted(() => ({
  createExecutorSnapshotMock: vi.fn(),
  getExecutorSnapshotMock: vi.fn(),
  deleteExecutorSnapshotMock: vi.fn(),
  getExecutorSnapshotsMock: vi.fn(),
  lockExecutorSnapshotMock: vi.fn(),
  unlockExecutorSnapshotMock: vi.fn(),
  toastErrorMock: vi.fn(),
  toastSuccessMock: vi.fn(),
}))

vi.mock("react-i18next", async (importOriginal) => ({
  ...await importOriginal<typeof import("react-i18next")>(),
  ...await import("./i18n-mock"),
}))

vi.mock("@/api/client", () => ({
  api: {
    createExecutorSnapshot: createExecutorSnapshotMock,
    getExecutorSnapshot: getExecutorSnapshotMock,
    deleteExecutorSnapshot: deleteExecutorSnapshotMock,
    getExecutorSnapshots: getExecutorSnapshotsMock,
    lockExecutorSnapshot: lockExecutorSnapshotMock,
    unlockExecutorSnapshot: unlockExecutorSnapshotMock,
  },
}))

vi.mock("sonner", () => ({
  toast: {
    error: toastErrorMock,
    success: toastSuccessMock,
  },
}))

vi.mock("@/hooks/use-page-size", () => ({
  usePageSize: () => [10, vi.fn()] as const,
}))

vi.mock("@/components/common/DataPagination", () => ({
  DataPagination: () => <div data-testid="data-pagination" />,
}))

vi.mock("@/components/executors/ExecutorRollbackDialog", () => ({
  ExecutorRollbackDialog: () => <div data-testid="executor-rollback-dialog" />,
}))

import { ExecutorSnapshotsPanel } from "@/components/executors/ExecutorSnapshotsPanel"


function createSnapshot(overrides: Partial<SnapshotListItem> = {}): SnapshotListItem {
  return {
    id: 42,
    created_at: "2026-04-25T10:00:00Z",
    trigger: "pre_update",
    image_at_capture: "docker.io/library/sample:1.0.0",
    executor_run_id: 100,
    unredacted_persisted: false,
    locked: false,
    ...overrides,
  }
}

function paginatedSnapshots(items: SnapshotListItem[]): PaginatedSnapshots {
  return {
    items,
    total: items.length,
    page: 1,
    page_size: 10,
  }
}

function renderWithQueryClient(ui: ReactElement) {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  })

  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>,
  )
}

describe("ExecutorSnapshotsPanel", () => {
  beforeEach(() => {
    createExecutorSnapshotMock.mockReset()
    getExecutorSnapshotMock.mockReset()
    deleteExecutorSnapshotMock.mockReset()
    getExecutorSnapshotsMock.mockReset()
    lockExecutorSnapshotMock.mockReset()
    unlockExecutorSnapshotMock.mockReset()
    toastErrorMock.mockReset()
    toastSuccessMock.mockReset()
  })

  it.each(["verified", "invalid", "legacy_unverified", undefined] as const)("shows actual stored integrity %s, not a redaction/share warning", async integrity => {
    getExecutorSnapshotsMock.mockResolvedValue(paginatedSnapshots([createSnapshot({ unredacted_persisted: true, integrity_status: integrity })]))
    renderWithQueryClient(<ExecutorSnapshotsPanel executor={createExecutor()} />)
    const row = await screen.findByTestId("executor-snapshot-item")
    expect(within(row).getByText(`executors.snapshots.integrity.${integrity ?? "unknown"}`)).toBeInTheDocument()
    expect(screen.getByText("executors.snapshots.configurationNote")).toBeInTheDocument()
    expect(screen.queryByText("executors.snapshots.banners.unredacted")).not.toBeInTheDocument()
  })

  it("accepts 256 Unicode characters, preserves a failed note and refreshes after capture", async () => {
    const note = "🧪".repeat(256)
    getExecutorSnapshotsMock.mockResolvedValueOnce(paginatedSnapshots([]))
      .mockResolvedValue(paginatedSnapshots([createSnapshot({ trigger: "manual", note })]))
    createExecutorSnapshotMock.mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce({ id: 42 })
    renderWithQueryClient(<ExecutorSnapshotsPanel executor={createExecutor({ id: 7 })} />)
    await screen.findByText("executors.snapshots.noSnapshots")
    fireEvent.click(screen.getByRole("button", { name: "executors.snapshots.actions.create" }))
    const dialog = within(screen.getByRole("dialog"))
    const input = dialog.getByRole("textbox", { name: "executors.snapshots.note" })
    const submit = dialog.getByRole("button", { name: "executors.snapshots.actions.create" })
    fireEvent.change(input, { target: { value: `${note}x` } })
    expect(submit).toBeDisabled()
    expect(input).toHaveAttribute("aria-invalid", "true")
    fireEvent.change(input, { target: { value: note } })
    fireEvent.click(submit)
    expect(await dialog.findByRole("alert")).toHaveTextContent("executors.snapshots.toasts.createFailed")
    expect(input).toHaveValue(note)
    fireEvent.click(submit)
    expect(await screen.findByTestId("executor-snapshot-item")).toHaveTextContent(note)
    expect(createExecutorSnapshotMock).toHaveBeenCalledWith(7, note)
    expect(toastSuccessMock).toHaveBeenCalledWith("executors.snapshots.toasts.created")
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument()
  })

  it("fetches safe details only on demand, with a retry and no raw snapshot payload", async () => {
    const snapshot = createSnapshot({ recovery_scope: "helm_configuration", chart_name: "nginx", chart_version: "2.1.0",
      namespace: "test", release_name: "proxy", revision: 3, image_at_capture: null, note: "before migration" })
    getExecutorSnapshotsMock.mockResolvedValue(paginatedSnapshots([snapshot]))
    getExecutorSnapshotMock.mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce({
      ...snapshot, app_version: "1.27.0", chart_digest: "sha256:chart", services: { web: "nginx:1.27" },
      image_digests: { web: "sha256:immutable" }, snapshot_data: { token: "MUST_NOT_RENDER" },
    })
    renderWithQueryClient(<ExecutorSnapshotsPanel executor={createExecutor({ id: 7 })} />)
    const row = within(await screen.findByTestId("executor-snapshot-item"))
    expect(row.getByText("before migration")).toBeInTheDocument()
    expect(row.getByText("test/proxy")).toBeInTheDocument()
    expect(row.getByText("2.1.0")).toBeInTheDocument()
    expect(row.getByText("3")).toBeInTheDocument()
    expect(getExecutorSnapshotMock).not.toHaveBeenCalled()
    fireEvent.click(row.getByText("executors.snapshots.actions.details"))
    const dialog = within(screen.getByRole("dialog"))
    fireEvent.click(await dialog.findByText("common.retry"))
    await dialog.findByText("sha256:chart")
    expect(getExecutorSnapshotMock).toHaveBeenCalledWith(7, 42)
    for (const text of ["sha256:immutable", "nginx:1.27", "web", "1.27.0"]) expect(dialog.getByText(text)).toBeInTheDocument()
    expect(document.body).not.toHaveTextContent("MUST_NOT_RENDER")
  })

  it("protects referenced snapshots from deletion while allowing recovery to be retried", async () => {
    getExecutorSnapshotsMock.mockResolvedValue(paginatedSnapshots([createSnapshot({ recovery_task_id: 57 })]))
    renderWithQueryClient(<ExecutorSnapshotsPanel executor={createExecutor()} />)
    const row = within(await screen.findByTestId("executor-snapshot-item"))
    expect(row.getByRole("link")).toHaveAttribute("href", "/tasks?task=57")
    expect(row.getByTestId("executor-snapshot-delete")).toBeDisabled()
    expect(row.getByTestId("executor-snapshot-rollback")).toBeEnabled()
  })

  it.each(["invalid", "legacy_unverified", "missing_evidence", "busy"] as const)("honors the %s blocker", async recovery_blocker => {
    getExecutorSnapshotsMock.mockResolvedValue(paginatedSnapshots([createSnapshot({ recovery_blocker })]))
    renderWithQueryClient(<ExecutorSnapshotsPanel executor={createExecutor()} />)
    const row = within(await screen.findByTestId("executor-snapshot-item"))
    expect(row.getByText(`executors.snapshots.blockers.${recovery_blocker}`)).toBeInTheDocument()
    expect(row.getByTestId("executor-snapshot-delete").hasAttribute("disabled")).toBe(recovery_blocker === "busy")
    expect(row.getByTestId("executor-snapshot-rollback").hasAttribute("disabled")).toBe(recovery_blocker !== "busy")
  })

  it("reserves SSH fault actions for locked snapshots only", async () => {
    getExecutorSnapshotsMock.mockResolvedValue(paginatedSnapshots([
      createSnapshot({ id: 1, locked: true, recovery_scope: "ssh_files" }),
      createSnapshot({ id: 2, recovery_scope: "ssh_services" }),
    ]))
    renderWithQueryClient(<ExecutorSnapshotsPanel executor={createExecutor({ deployment_environment_type: "ssh" })} />)
    const [locked, normal] = await screen.findAllByTestId("executor-snapshot-item")
    expect(within(locked).getByText("sshExecutor.restoreFiles")).toBeEnabled()
    expect(within(locked).getByText("sshExecutor.verifyUnlock")).toBeEnabled()
    expect(within(locked).queryByTestId("executor-snapshot-rollback")).not.toBeInTheDocument()
    expect(within(normal).getByTestId("executor-snapshot-rollback")).toBeEnabled()
    expect(within(normal).queryByText("sshExecutor.restoreFiles")).not.toBeInTheDocument()
  })

  it("renders delete action immediately before rollback for each snapshot", async () => {
    getExecutorSnapshotsMock.mockResolvedValue(paginatedSnapshots([createSnapshot()]))

    renderWithQueryClient(<ExecutorSnapshotsPanel executor={createExecutor()} refreshKey={0} />)

    const snapshotItem = await screen.findByTestId("executor-snapshot-item")
    const buttons = within(snapshotItem).getAllByRole("button")

    expect(buttons).toHaveLength(4)
    expect(buttons[0]).toHaveAccessibleName("executors.snapshots.actions.details")
    expect(buttons[2]).toHaveAccessibleName("executors.snapshots.actions.delete")
    expect(buttons[3]).toHaveAccessibleName("executors.snapshots.actions.rollback")
  })

  it("deletes a snapshot after confirmation and reloads the list", async () => {
    getExecutorSnapshotsMock.mockImplementation(() =>
      Promise.resolve(
        deleteExecutorSnapshotMock.mock.calls.length > 0
          ? paginatedSnapshots([])
          : paginatedSnapshots([createSnapshot({ id: 42 })]),
      ),
    )
    deleteExecutorSnapshotMock.mockResolvedValue({ message: "ok", deleted: 1 })

    renderWithQueryClient(<ExecutorSnapshotsPanel executor={createExecutor({ id: 7 })} refreshKey={0} />)

    const snapshotItem = await screen.findByTestId("executor-snapshot-item")
    fireEvent.click(within(snapshotItem).getByRole("button", { name: "executors.snapshots.actions.delete" }))
    fireEvent.click(screen.getByRole("button", { name: "executors.snapshots.deleteDialog.confirm" }))

    await waitFor(() => {
      expect(deleteExecutorSnapshotMock).toHaveBeenCalledWith(7, 42)
    })

    expect(toastSuccessMock).toHaveBeenCalledWith("executors.snapshots.toasts.deleteSuccess")
    expect(await screen.findByText("executors.snapshots.noSnapshots")).toBeInTheDocument()
    expect(getExecutorSnapshotsMock).toHaveBeenCalledTimes(2)
  })

  it("shows an error toast when snapshot deletion fails", async () => {
    getExecutorSnapshotsMock.mockResolvedValue(paginatedSnapshots([createSnapshot({ id: 42 })]))
    deleteExecutorSnapshotMock.mockRejectedValue(new Error("delete failed"))

    renderWithQueryClient(<ExecutorSnapshotsPanel executor={createExecutor({ id: 7 })} refreshKey={0} />)

    const snapshotItem = await screen.findByTestId("executor-snapshot-item")
    fireEvent.click(within(snapshotItem).getByRole("button", { name: "executors.snapshots.actions.delete" }))
    fireEvent.click(screen.getByRole("button", { name: "executors.snapshots.deleteDialog.confirm" }))

    await waitFor(() => {
      expect(deleteExecutorSnapshotMock).toHaveBeenCalledWith(7, 42)
    })

    expect(toastErrorMock).toHaveBeenCalledWith("executors.snapshots.toasts.deleteFailed")
  })

  it("disables the delete button for locked snapshots", async () => {
    getExecutorSnapshotsMock.mockResolvedValue(
      paginatedSnapshots([createSnapshot({ id: 42, locked: true })]),
    )

    renderWithQueryClient(<ExecutorSnapshotsPanel executor={createExecutor({ id: 1 })} refreshKey={0} />)

    const snapshotItem = await screen.findByTestId("executor-snapshot-item")
    const deleteButton = within(snapshotItem).getByRole("button", {
      name: "executors.snapshots.actions.delete",
    })
    expect(deleteButton).toBeDisabled()
  })

  it("shows a locked badge for locked snapshots", async () => {
    getExecutorSnapshotsMock.mockResolvedValue(
      paginatedSnapshots([createSnapshot({ id: 42, locked: true })]),
    )

    renderWithQueryClient(<ExecutorSnapshotsPanel executor={createExecutor({ id: 1 })} refreshKey={0} />)

    await screen.findByTestId("executor-snapshot-locked-badge")
  })

  it("does not show a locked badge for unlocked snapshots", async () => {
    getExecutorSnapshotsMock.mockResolvedValue(
      paginatedSnapshots([createSnapshot({ id: 42, locked: false })]),
    )

    renderWithQueryClient(<ExecutorSnapshotsPanel executor={createExecutor({ id: 1 })} refreshKey={0} />)

    await screen.findByTestId("executor-snapshot-item")
    expect(screen.queryByTestId("executor-snapshot-locked-badge")).toBeNull()
  })

  it("calls lockExecutorSnapshot and shows success toast when locking an unlocked snapshot", async () => {
    getExecutorSnapshotsMock.mockResolvedValue(
      paginatedSnapshots([createSnapshot({ id: 42, locked: false })]),
    )
    lockExecutorSnapshotMock.mockResolvedValue({ message: "Snapshot locked", locked: true })

    renderWithQueryClient(<ExecutorSnapshotsPanel executor={createExecutor({ id: 7 })} refreshKey={0} />)

    const snapshotItem = await screen.findByTestId("executor-snapshot-item")
    fireEvent.click(within(snapshotItem).getByTestId("executor-snapshot-lock"))

    await waitFor(() => {
      expect(lockExecutorSnapshotMock).toHaveBeenCalledWith(7, 42)
    })
    expect(toastSuccessMock).toHaveBeenCalledWith("executors.snapshots.toasts.lockSuccess")
  })

  it("calls unlockExecutorSnapshot and shows success toast when unlocking a locked snapshot", async () => {
    getExecutorSnapshotsMock.mockResolvedValue(
      paginatedSnapshots([createSnapshot({ id: 42, locked: true })]),
    )
    unlockExecutorSnapshotMock.mockResolvedValue({ message: "Snapshot unlocked", locked: false })

    renderWithQueryClient(<ExecutorSnapshotsPanel executor={createExecutor({ id: 7 })} refreshKey={0} />)

    const snapshotItem = await screen.findByTestId("executor-snapshot-item")
    fireEvent.click(within(snapshotItem).getByTestId("executor-snapshot-unlock"))

    await waitFor(() => {
      expect(unlockExecutorSnapshotMock).toHaveBeenCalledWith(7, 42)
    })
    expect(toastSuccessMock).toHaveBeenCalledWith("executors.snapshots.toasts.unlockSuccess")
  })

  it("shows an error toast when locking fails", async () => {
    getExecutorSnapshotsMock.mockResolvedValue(
      paginatedSnapshots([createSnapshot({ id: 42, locked: false })]),
    )
    lockExecutorSnapshotMock.mockRejectedValue(new Error("lock failed"))

    renderWithQueryClient(<ExecutorSnapshotsPanel executor={createExecutor({ id: 7 })} refreshKey={0} />)

    const snapshotItem = await screen.findByTestId("executor-snapshot-item")
    fireEvent.click(within(snapshotItem).getByTestId("executor-snapshot-lock"))

    await waitFor(() => {
      expect(lockExecutorSnapshotMock).toHaveBeenCalledWith(7, 42)
    })
    expect(toastErrorMock).toHaveBeenCalledWith("executors.snapshots.toasts.lockFailed")
  })
})
