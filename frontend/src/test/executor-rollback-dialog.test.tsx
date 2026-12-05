import { act, fireEvent, render, screen, waitFor } from "@testing-library/react"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import type { ExecutorListItem, RollbackResponse, SnapshotListItem } from "@/api/types"

const reviewedDiff = { scope: "container_configuration", lines: [], truncated: false, current_missing: false, review_fingerprint: "reviewed-config" }

const {
  mutateAsyncMock,
  previewMock,
  previewRefetchMock,
  onOpenChangeMock,
  onSuccessMock,
  toastErrorMock,
  toastLoadingMock,
  toastInfoMock,
  toastSuccessMock,
  translateMock,
} = vi.hoisted(() => ({
  mutateAsyncMock: vi.fn(),
  previewMock: vi.fn(),
  previewRefetchMock: vi.fn(),
  onOpenChangeMock: vi.fn(),
  onSuccessMock: vi.fn(),
  toastErrorMock: vi.fn(),
  toastLoadingMock: vi.fn(() => "rollback-toast"),
  toastSuccessMock: vi.fn(),
  toastInfoMock: vi.fn(),
  translateMock: (key: string, options?: { defaultValue?: string; name?: string; operation?: string }) => key === "tasks.submitted" ? `${key}:${options?.name}:${options?.operation}` : options?.defaultValue ?? key,
}))

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: translateMock,
  }),
}))

vi.mock("sonner", () => ({
  toast: {
    error: toastErrorMock,
    loading: toastLoadingMock,
    info: toastInfoMock,
    success: toastSuccessMock,
  },
}))

vi.mock("@/hooks/queries", () => ({
  useExecutorRollbackPreview: previewMock,
  useRollbackExecutor: () => ({
    mutateAsync: mutateAsyncMock,
  }),
}))

import { ExecutorRollbackDialog } from "@/components/executors/ExecutorRollbackDialog"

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
    id: overrides.id ?? 7,
    name: overrides.name ?? "sample-executor",
    runtime_type: overrides.runtime_type ?? "docker",
    runtime_connection_id: overrides.runtime_connection_id ?? 1,
    tracker_name: overrides.tracker_name ?? "sample-tracker",
    tracker_source_id: overrides.tracker_source_id ?? 1,
    channel_name: overrides.channel_name ?? "stable",
    enabled: overrides.enabled ?? true,
    update_mode: overrides.update_mode ?? "manual",
    image_selection_mode: overrides.image_selection_mode ?? "replace_tag_on_current_image",
    image_reference_mode: overrides.image_reference_mode ?? "digest",
    target_ref: overrides.target_ref ?? {
      mode: "container",
      container_id: "abc123",
      container_name: "sample",
    },
    maintenance_window: overrides.maintenance_window,
    description: overrides.description,
    runtime_connection_name: overrides.runtime_connection_name,
    status: overrides.status ?? {
      executor_id: overrides.id ?? 7,
      last_run_at: null,
      last_result: null,
      last_error: null,
      last_version: "docker.io/library/sample:2.0.0",
    },
  }
}

function createSnapshot(overrides: Partial<SnapshotListItem> = {}): SnapshotListItem {
  return {
    id: overrides.id ?? 42,
    created_at: overrides.created_at ?? "2026-04-25T10:00:00Z",
    trigger: overrides.trigger ?? "pre_update",
    image_at_capture: "image_at_capture" in overrides ? overrides.image_at_capture! : "docker.io/library/sample:1.0.0",
    executor_run_id: "executor_run_id" in overrides ? overrides.executor_run_id! : 100,
    unredacted_persisted: overrides.unredacted_persisted ?? false,
    locked: overrides.locked ?? false,
  }
}

function createRollbackResponse(overrides: Partial<RollbackResponse> = {}): RollbackResponse {
  return {
    run: overrides.run ?? {
      id: 101,
      executor_id: 7,
      started_at: "2026-04-25T10:01:00Z",
      status: "success",
      from_version: "docker.io/library/sample:2.0.0",
      to_version: "docker.io/library/sample:1.0.0",
      message: "manual rollback to snapshot 42",
      diagnostics: null,
    },
    recovery_outcome: overrides.recovery_outcome ?? "succeeded",
    recovery_error: overrides.recovery_error,
  }
}

function renderDialog() {
  return render(
    <ExecutorRollbackDialog
      executor={createExecutor()}
      snapshot={createSnapshot()}
      open
      onOpenChange={onOpenChangeMock}
      onSuccess={onSuccessMock}
    />,
  )
}

describe("ExecutorRollbackDialog", () => {
  it("identifies the executor and rollback operation without reporting completion", async () => {
    mutateAsyncMock.mockResolvedValue({task_id: 7, status: "queued"})
    renderDialog()
    fireEvent.change(screen.getByLabelText("executors.rollback.dialog.confirmPrompt"), {target: {value: "sample-executor"}})
    fireEvent.click(screen.getByRole("button", {name: "executors.rollback.dialog.confirmLabel"}))
    await waitFor(() => expect(toastInfoMock).toHaveBeenCalledWith("tasks.submitted:sample-executor:executors.snapshots.actions.rollback", {id: "rollback-toast"}))
    expect(toastSuccessMock).not.toHaveBeenCalled()
  })
  beforeEach(() => {
    previewMock.mockReturnValue({ data: { snapshot_id: 42, integrity_status: "verified", snapshot_valid: true, validation_error: null, mutation_performed: false, configuration_diff: reviewedDiff }, isFetching: false, isError: false, refetch: previewRefetchMock })
    mutateAsyncMock.mockReset()
    onOpenChangeMock.mockReset()
    onSuccessMock.mockReset()
    toastErrorMock.mockReset()
    toastLoadingMock.mockClear()
    toastInfoMock.mockClear()
    toastSuccessMock.mockReset()
    vi.spyOn(console, "error").mockImplementation(() => undefined)
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it.each([
    ["pending", { isFetching: true }],
    ["request error", { isError: true }],
    ["invalid snapshot", { data: { snapshot_id: 42, integrity_status: "verified", snapshot_valid: false, validation_error: "Snapshot missing required field: container_attrs", mutation_performed: false } }],
    ["legacy integrity", { data: { snapshot_id: 42, integrity_status: "legacy_unverified", snapshot_valid: true, mutation_performed: false } }],
    ["other snapshot", { data: { snapshot_id: 99, integrity_status: "verified", snapshot_valid: true, mutation_performed: false } }],
    ["no preview", { data: undefined }],
    ["missing diff", { data: { snapshot_id: 42, integrity_status: "verified", snapshot_valid: true, mutation_performed: false } }],
    ["truncated diff", { data: { snapshot_id: 42, integrity_status: "verified", snapshot_valid: true, mutation_performed: false, configuration_diff: { ...reviewedDiff, truncated: true } } }],
  ])("blocks recovery when preview is %s", (_name, override) => {
    previewMock.mockReturnValue({ data: { snapshot_id: 42, integrity_status: "verified", snapshot_valid: true, validation_error: null, mutation_performed: false, configuration_diff: reviewedDiff }, isFetching: false, isError: false, ...override })
    renderDialog()
    fireEvent.change(screen.getByLabelText("executors.rollback.dialog.confirmPrompt"), { target: { value: "sample-executor" } })
    const button = screen.getByTestId("executor-rollback-confirm")
    expect(button).toBeDisabled()
    fireEvent.click(button)
    expect(mutateAsyncMock).not.toHaveBeenCalled()
    if (_name === "invalid snapshot") expect(screen.getByRole("alert")).toHaveTextContent("Snapshot missing required field: container_attrs")
    expect(previewMock).toHaveBeenCalledWith(7, 42)
  })

  it("rechecks a failed preview without starting recovery", () => {
    previewRefetchMock.mockClear()
    previewMock.mockReturnValue({ data: undefined, isFetching: false, isError: true, refetch: previewRefetchMock })
    renderDialog()
    fireEvent.click(screen.getByRole("button", { name: "executors.rollback.dialog.recheck" }))
    expect(previewRefetchMock).toHaveBeenCalledOnce()
    expect(mutateAsyncMock).not.toHaveBeenCalled()
  })

  it("shows rollback request feedback immediately before the request resolves", async () => {
    const rollbackRequest = deferred<RollbackResponse>()
    mutateAsyncMock.mockReturnValue(rollbackRequest.promise)

    renderDialog()

    fireEvent.change(screen.getByLabelText("executors.rollback.dialog.confirmPrompt"), {
      target: { value: "sample-executor" },
    })
    fireEvent.click(screen.getByRole("button", { name: "executors.rollback.dialog.confirmLabel" }))

    expect(mutateAsyncMock).toHaveBeenCalledWith({ executorId: 7, snapshotId: 42, reviewFingerprint: "reviewed-config" })
    expect(toastLoadingMock).toHaveBeenCalledWith("executors.rollback.toasts.submitting")
    expect(toastSuccessMock).not.toHaveBeenCalled()
    expect(toastErrorMock).not.toHaveBeenCalled()

    await act(async () => {
      rollbackRequest.resolve(createRollbackResponse())
      await rollbackRequest.promise
    })

    expect(toastSuccessMock).toHaveBeenCalledWith("executors.rollback.toasts.success", { id: "rollback-toast" })
    expect(onSuccessMock).toHaveBeenCalledTimes(1)
    await waitFor(() => {
      expect(onOpenChangeMock).toHaveBeenCalledWith(false)
    })
  })

  it("replaces the pending toast when rollback enqueue fails", async () => {
    mutateAsyncMock.mockRejectedValue({ response: { status: 409 } })

    renderDialog()

    fireEvent.change(screen.getByLabelText("executors.rollback.dialog.confirmPrompt"), {
      target: { value: "sample-executor" },
    })
    fireEvent.click(screen.getByRole("button", { name: "executors.rollback.dialog.confirmLabel" }))

    expect(toastLoadingMock).toHaveBeenCalledWith("executors.rollback.toasts.submitting")

    await waitFor(() => {
      expect(toastErrorMock).toHaveBeenCalledWith("executors.rollback.toasts.conflict", {
        id: "rollback-toast",
        description: undefined,
      })
    })
    expect(toastSuccessMock).not.toHaveBeenCalled()
    expect(previewRefetchMock).toHaveBeenCalled()
    expect(screen.getByLabelText("executors.rollback.dialog.confirmPrompt")).toHaveValue("")
    expect(screen.getByRole("button", { name: "executors.rollback.dialog.confirmLabel" })).toBeDisabled()
  })

  it("requires confirmation again and submits only the refreshed fingerprint for the same snapshot", async () => {
    mutateAsyncMock.mockRejectedValueOnce({ response: { status: 409 } }).mockResolvedValueOnce({ task_id: 9, status: "queued" })
    previewRefetchMock.mockImplementationOnce(() => {
      previewMock.mockReturnValue({ data: { snapshot_id: 42, integrity_status: "verified", snapshot_valid: true, mutation_performed: false, configuration_diff: { ...reviewedDiff, review_fingerprint: "refreshed-config" } }, isFetching: false, isError: false, refetch: previewRefetchMock })
    })
    renderDialog()
    const input = screen.getByLabelText("executors.rollback.dialog.confirmPrompt")
    const submit = screen.getByRole("button", { name: "executors.rollback.dialog.confirmLabel" })
    fireEvent.change(input, { target: { value: "sample-executor" } })
    fireEvent.click(submit)
    await waitFor(() => expect(previewRefetchMock).toHaveBeenCalledOnce())
    expect(input).toHaveValue("")
    expect(submit).toBeDisabled()
    expect(mutateAsyncMock).toHaveBeenCalledTimes(1)
    fireEvent.change(input, { target: { value: "sample-executor" } })
    fireEvent.click(submit)
    await waitFor(() => expect(mutateAsyncMock).toHaveBeenNthCalledWith(2, { executorId: 7, snapshotId: 42, reviewFingerprint: "refreshed-config" }))
  })
  it("keeps API failure details visible on general rollback failures", async () => {
    mutateAsyncMock.mockRejectedValue({
      response: {
        status: 500,
        data: { detail: "runtime adapter failed" },
      },
    })

    renderDialog()

    fireEvent.change(screen.getByLabelText("executors.rollback.dialog.confirmPrompt"), {
      target: { value: "sample-executor" },
    })
    fireEvent.click(screen.getByRole("button", { name: "executors.rollback.dialog.confirmLabel" }))

    await waitFor(() => {
      expect(toastErrorMock).toHaveBeenCalledWith("runtime adapter failed", { id: "rollback-toast" })
    })
  })
})
