import { act, fireEvent, render, screen, waitFor } from "@testing-library/react"
import { assertNoActWarnings } from "./assert-no-act-warnings"
import { beforeEach, describe, expect, it, vi } from "vitest"

import type { ExecutorConfig, TrackerStatus } from "@/api/types"
import { createRuntimeConnection } from "./factories"
import { ExecutorSheet } from "@/components/executors/ExecutorSheet"

assertNoActWarnings()

globalThis.ResizeObserver = class ResizeObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
}

const {
  analyzeSSHComposeMock,
  discoverSSHComposeMock,
  getExecutorConfigMock,
  tMock,
  updateExecutorMock,
} = vi.hoisted(() => ({
  analyzeSSHComposeMock: vi.fn(),
  discoverSSHComposeMock: vi.fn(),
  getExecutorConfigMock: vi.fn(),
  tMock: (key: string, options?: Record<string, unknown>) => {
    if (key === "executors.discovery.runtimeSummary") {
      return `${String(options?.name)} (${String(options?.type)})`
    }
    if (key === "executors.target.serviceCountSummary") {
      return `${String(options?.count)} services`
    }
    return key
  },
  updateExecutorMock: vi.fn(),
}))

vi.mock("@/api/client", () => ({
  api: {
    analyzeSSHCompose: analyzeSSHComposeMock,
    discoverSSHCompose: discoverSSHComposeMock,
    getExecutorConfig: getExecutorConfigMock,
    updateExecutor: updateExecutorMock,
  },
}))

vi.mock("react-i18next", async (importOriginal) => {
  const actual = await importOriginal<typeof import("react-i18next")>()

  return {
    ...actual,
    useTranslation: () => ({
      t: tMock,
      i18n: { language: "en" },
    }),
  }
})


function createTracker(overrides: Partial<TrackerStatus> = {}): TrackerStatus {
  return {
    id: overrides.id ?? 1,
    name: overrides.name ?? "release-tracker",
    enabled: overrides.enabled ?? true,
    description: overrides.description ?? null,
    changelog_policy: overrides.changelog_policy,
    primary_changelog_source_key: overrides.primary_changelog_source_key ?? "image",
    sources: overrides.sources ?? [
      {
        id: 9,
        channel_key: "image",
        channel_type: "container",
        enabled: true,
        channel_config: { image: "ghcr.io/acme/api" },
        release_channels: [
          { release_channel_key: "image-stable", name: "stable", type: "release", enabled: true },
        ],
        channel_rank: 0,
        source_key: "image",
        source_type: "container",
        source_config: { image: "ghcr.io/acme/api" },
        source_rank: 0,
      },
    ],
    interval: overrides.interval ?? 360,
    version_sort_mode: overrides.version_sort_mode ?? "published_at",
    fetch_limit: overrides.fetch_limit ?? 10,
    fetch_timeout: overrides.fetch_timeout ?? 15,
    fallback_tags: overrides.fallback_tags ?? false,
    github_fetch_mode: overrides.github_fetch_mode ?? "rest_first",
    channels: overrides.channels ?? [],
    status: overrides.status ?? {
      last_check: null,
      last_version: "1.2.3",
      error: null,
      source_count: 1,
      enabled_source_count: 1,
      source_types: ["container"],
    },
  }
}

function createExecutorConfig(overrides: Partial<ExecutorConfig> = {}): ExecutorConfig {
  return {
    id: overrides.id ?? 5,
    name: overrides.name ?? "release-api-executor",
    runtime_type: overrides.runtime_type ?? "docker",
    runtime_connection_id: overrides.runtime_connection_id ?? 1,
    tracker_name: overrides.tracker_name ?? "release-tracker",
    tracker_source_id: overrides.tracker_source_id ?? 9,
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
    service_bindings: overrides.service_bindings ?? [],
    maintenance_window: overrides.maintenance_window ?? null,
    description: overrides.description ?? null,
  }
}

function editProps() {
  return {
    open: true,
    onOpenChange: vi.fn(),
    runtimeConnections: [createRuntimeConnection()],
    trackers: [createTracker()],
    systemTimezone: "UTC",
    onSuccess: vi.fn(),
  }
}

describe("ExecutorSheet edit bindings", () => {
  beforeEach(() => {
    Element.prototype.scrollIntoView = vi.fn()
    analyzeSSHComposeMock.mockReset()
    discoverSSHComposeMock.mockReset()
    getExecutorConfigMock.mockReset()
    updateExecutorMock.mockReset()
    updateExecutorMock.mockResolvedValue(undefined)
  })

  it("ignores a late config after switching executors and saves only the current binding", async () => {
    let resolveFirst!: (config: ExecutorConfig) => void
    getExecutorConfigMock.mockReturnValueOnce(new Promise<ExecutorConfig>(resolve => { resolveFirst = resolve }))
      .mockResolvedValueOnce(createExecutorConfig({ id: 6, name: "second" }))
    const props = editProps()
    const view = render(<ExecutorSheet {...props} executorId={5} />)
    view.rerender(<ExecutorSheet {...props} executorId={6} />)
    await screen.findByDisplayValue("second")
    await act(async () => resolveFirst(createExecutorConfig()))
    expect(screen.getByDisplayValue("second")).toBeVisible()
    fireEvent.click(screen.getByRole("button", { name: /executors.steps.review/ }))
    fireEvent.click(screen.getByRole("button", { name: "common.save" }))
    await waitFor(() => expect(updateExecutorMock).toHaveBeenCalledWith(6, expect.objectContaining({ name: "second" })))
  })

  it("blocks navigation and submission while loading and after an edit fails", async () => {
    let rejectSecond!: (error: Error) => void
    getExecutorConfigMock.mockResolvedValueOnce(createExecutorConfig())
      .mockReturnValueOnce(new Promise((_, reject) => { rejectSecond = reject }))
    const props = editProps()
    const view = render(<ExecutorSheet {...props} executorId={5} />)
    await screen.findByDisplayValue("release-api-executor")
    view.rerender(<ExecutorSheet {...props} executorId={6} />)
    expect(screen.queryByDisplayValue("release-api-executor")).not.toBeInTheDocument()
    expect(screen.getByRole("button", { name: "executors.actions.continue" })).toBeDisabled()
    fireEvent.click(screen.getByRole("button", { name: /executors.steps.review/ }))
    expect(screen.queryByRole("button", { name: "common.save" })).not.toBeInTheDocument()
    vi.mocked(console.error).mockImplementationOnce(() => {})
    await act(async () => rejectSecond(new Error("unavailable")))
    expect(screen.getByRole("alert")).toHaveTextContent("executors.toasts.loadConfigFailed")
    expect(screen.getByRole("button", { name: "executors.actions.continue" })).toBeDisabled()
    fireEvent.click(screen.getByRole("button", { name: /executors.steps.review/ }))
    expect(screen.queryByRole("button", { name: "common.save" })).not.toBeInTheDocument()
    expect(updateExecutorMock).not.toHaveBeenCalled()
  })

  it("ignores a failed request from an earlier opening of the same executor", async () => {
    let rejectFirst!: (error: Error) => void
    getExecutorConfigMock.mockReturnValueOnce(new Promise((_, reject) => { rejectFirst = reject }))
      .mockResolvedValueOnce(createExecutorConfig())
    const props = editProps()
    const view = render(<ExecutorSheet {...props} executorId={5} />)
    view.rerender(<ExecutorSheet {...props} open={false} executorId={5} />)
    view.rerender(<ExecutorSheet {...props} executorId={5} />)
    await screen.findByDisplayValue("release-api-executor")
    await act(async () => rejectFirst(new Error("stale")))
    expect(console.error).not.toHaveBeenCalledWith("Failed to load executor config", expect.anything())
    expect(screen.getByRole("button", { name: "executors.actions.continue" })).toBeEnabled()
  })

  it("blocks review navigation while SSH Compose analysis is pending", async () => {
    discoverSSHComposeMock.mockReturnValue(new Promise(() => undefined))

    await act(async () => {
      render(
        <ExecutorSheet
          open
          onOpenChange={vi.fn()}
          executorId={null}
          runtimeConnections={[createRuntimeConnection({ id: 7, name: "example-ssh", type: "ssh" })]}
          trackers={[createTracker()]}
          systemTimezone="UTC"
          onSuccess={vi.fn()}
        />,
      )
    })

    const continueButton = screen.getByRole("button", { name: "executors.actions.continue" })
    expect(continueButton).toBeDisabled()
    fireEvent.click(screen.getByRole("button", { name: /executors.steps.review/ }))
    expect(screen.getByText("sshExecutor.title")).toBeInTheDocument()
    expect(screen.queryByText("executors.sections.review")).not.toBeInTheDocument()
    expect(analyzeSSHComposeMock).not.toHaveBeenCalled()
  })

  it("does not rediscover the SSH target when navigating back from bindings", async () => {
    discoverSSHComposeMock.mockResolvedValue({
      items: [{ id: "0123456789abcdefabcd", engine: "docker", project: "sample", working_dir: "/srv/sample", config_files: ["compose.yml"], env_files: [], profiles: [], tool: "docker_compose", tool_choices: ["docker_compose"], write_strategy: "source", services: ["api"], warnings: [] }],
      tools: [], warnings: [], truncated: false, read_only: true,
    })
    analyzeSSHComposeMock.mockResolvedValue({
      tools: [], selected_tool: "docker_compose", requires_tool_selection: false,
      services: [{ service: "api", image: "registry.example.test/team/api:1.0", expression: "registry.example.test/team/api:1.0", source: "compose", variable: null, write_file: "/srv/sample/compose.yml", safe_to_edit: true, warnings: [] }],
    })

    render(
      <ExecutorSheet
        open
        onOpenChange={vi.fn()}
        executorId={null}
        runtimeConnections={[createRuntimeConnection({ id: 7, name: "example-ssh", type: "ssh" })]}
        trackers={[createTracker()]}
        systemTimezone="UTC"
        onSuccess={vi.fn()}
      />,
    )

    fireEvent.change(screen.getByLabelText("executors.fields.name"), { target: { value: "sample-executor" } })
    await waitFor(() => expect(screen.getByRole("button", { name: "sshExecutor.refreshProjects" })).toBeEnabled())
    fireEvent.keyDown(screen.getByRole("combobox", { name: "sshExecutor.discoveredProjects" }), { key: "ArrowDown" })
    fireEvent.click(await screen.findByRole("option", { name: "sample · docker · /srv/sample" }))
    await waitFor(() => expect(screen.getByRole("button", { name: "executors.actions.continue" })).toBeEnabled(), { timeout: 3000 })

    fireEvent.click(screen.getByRole("button", { name: "executors.actions.continue" }))
    await waitFor(() => expect(screen.getByText("executors.sections.binding")).toBeVisible())
    fireEvent.click(screen.getByRole("button", { name: "common.back" }))
    expect(screen.getByText("sshExecutor.title")).toBeVisible()
    expect(discoverSSHComposeMock).toHaveBeenCalledTimes(1)
    expect(analyzeSSHComposeMock).toHaveBeenCalledTimes(1)
  })

  it.each([false, true])("edits the Kubernetes pull policy binding (initially %s)", async (enabled) => {
    getExecutorConfigMock.mockResolvedValue(createExecutorConfig({
      id: 12,
      name: "sample_canary",
      runtime_type: "kubernetes",
      runtime_connection_id: 3,
      tracker_name: "sample_canary",
      tracker_source_id: 40,
      target_ref: {
        mode: "kubernetes_workload",
        namespace: "infra",
        ...(enabled ? { allow_never_pull_override: true } : {}),
        kind: "Deployment",
        name: "sample_canary",
        services: [{ service: "sample_canary-lkdsjfh", image: "registry.example.test/example/sample-canary:0.7.0-rc21" }],
        service_count: 1,
      },
      service_bindings: [{ service: "sample_canary-lkdsjfh", tracker_source_id: 40, channel_name: "stable" }],
    }))

    render(
      <ExecutorSheet
        open
        onOpenChange={vi.fn()}
        executorId={12}
        runtimeConnections={[createRuntimeConnection({ id: 3, name: "k3s", type: "kubernetes", config: { namespaces: ["apps"] } })]}
        trackers={[createTracker({
          name: "sample_canary",
          sources: [
            {
              id: 40,
              channel_key: "image",
              channel_type: "container",
              enabled: true,
              channel_config: { image: "registry.example.test/example/sample-canary" },
              release_channels: [
                { release_channel_key: "image-stable", name: "stable", type: "release", enabled: true },
              ],
              channel_rank: 0,
              source_key: "image",
              source_type: "container",
              source_config: { image: "registry.example.test/example/sample-canary" },
              source_rank: 0,
            },
          ],
        })]}
        systemTimezone="UTC"
        onSuccess={vi.fn()}
      />,
    )

    expect(await screen.findByDisplayValue("sample_canary")).toBeInTheDocument()
    expect(screen.queryByText("executors.binding.currentBinding")).not.toBeInTheDocument()
    expect(screen.queryByText("sample_canary-lkdsjfh / sample_canary / stable")).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole("button", {name:"executors.actions.continue"}))
    const control = await screen.findByRole("switch", {name:"executors.binding.allowNeverPullOverride"})
    expect(control).toHaveAttribute("aria-checked", String(enabled))
    fireEvent.click(control)
    fireEvent.click(screen.getByRole("button", {name:"executors.actions.continue"}))
    await screen.findByText("executors.sections.policy")
    fireEvent.click(screen.getByRole("button", {name:"executors.actions.continue"}))
    await screen.findByRole("button", { name: "common.save" })
    fireEvent.click(screen.getByRole("button", {name:"common.save"}))
    await waitFor(() => expect(updateExecutorMock).toHaveBeenCalled())
    const saved = updateExecutorMock.mock.calls[0]?.[1]?.target_ref
    expect(saved?.mode).toBe("kubernetes_workload")
    expect(saved?.allow_never_pull_override).toBe(enabled ? undefined : true)
    expect(screen.queryByText("executors.discovery.noTargetSelected")).not.toBeInTheDocument()
  })

  it("preserves the existing binding when an executor is opened for editing", async () => {
    getExecutorConfigMock.mockResolvedValue(createExecutorConfig())

    render(
      <ExecutorSheet
        open
        onOpenChange={vi.fn()}
        executorId={5}
        runtimeConnections={[createRuntimeConnection()]}
        trackers={[createTracker()]}
        systemTimezone="UTC"
        onSuccess={vi.fn()}
      />,
    )

    await waitFor(() => expect(screen.queryByText("common.loading")).not.toBeInTheDocument())

    fireEvent.click(screen.getByRole("button", { name: "executors.actions.continue" }))
    await waitFor(() => expect(screen.getByText("executors.sections.binding")).toBeInTheDocument())
    expect(screen.queryByRole("switch", {name:"executors.binding.allowNeverPullOverride"})).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole("button", { name: "executors.actions.continue" }))
    await waitFor(() => expect(screen.getByText("executors.sections.policy")).toBeInTheDocument())

    fireEvent.click(screen.getByRole("button", { name: "executors.actions.continue" }))
    await waitFor(() => expect(screen.getByText("executors.review.tracker")).toBeInTheDocument())

    fireEvent.click(screen.getByRole("button", { name: "common.save" }))

    await waitFor(() => expect(updateExecutorMock).toHaveBeenCalledOnce())
    expect(updateExecutorMock).toHaveBeenCalledWith(5, expect.objectContaining({
      tracker_name: "release-tracker",
      tracker_source_id: 9,
      channel_name: "stable",
    }))
  })
})
