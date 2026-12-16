import { fireEvent, render, screen } from "@testing-library/react"
import { useForm } from "react-hook-form"
import { describe, expect, it, vi } from "vitest"

import type { ExecutorTargetRef, DeploymentEnvironment, RuntimeTargetDiscoveryItem, TrackerStatus } from "@/api/types"
import { createDeploymentEnvironment } from "./factories"
import { ExecutorSheetBindingSection, ExecutorSheetReviewSection, ExecutorSheetTargetSection } from "@/components/executors/ExecutorSheetSections"
import { getGroupedBindingServiceOptions } from "@/components/executors/executorSheetHelpers"
import type { ExecutorFormValues } from "@/components/executors/executorSheetHelpers"
import { Form } from "@/components/ui/form"

vi.mock("react-i18next", async (importOriginal) => {
  const actual = await importOriginal<typeof import("react-i18next")>()

  return {
    ...actual,
    useTranslation: () => ({
      t: (key: string, options?: Record<string, unknown>) => {
        if (key === "executors.review.maintenanceSummary") {
          return `Maintenance window: ${String(options?.timezone)}, ${String(options?.start)}–${String(options?.end)}.`
        }
        return key
      },
      i18n: { language: "en" },
    }),
  }
})


function createFormValues(overrides: Partial<ExecutorFormValues> = {}): ExecutorFormValues {
  return {
    name: overrides.name ?? "portainer-executor",
    deployment_environment_type: overrides.deployment_environment_type ?? "docker",
    deployment_environment_id: overrides.deployment_environment_id ?? "1",
    tracker_name: overrides.tracker_name ?? "",
    tracker_source_id: overrides.tracker_source_id ?? "",
    channel_name: overrides.channel_name ?? "",
    enabled: overrides.enabled ?? true,
    update_mode: overrides.update_mode ?? "manual",
    image_selection_mode: overrides.image_selection_mode ?? "replace_tag_on_current_image",
    image_reference_mode: overrides.image_reference_mode ?? "digest",
    allow_never_pull_override: false,
    description: overrides.description ?? "",
    maintenance_timezone: overrides.maintenance_timezone ?? "UTC",
    maintenance_days: overrides.maintenance_days ?? [],
    maintenance_start_time: overrides.maintenance_start_time ?? "02:00",
    maintenance_end_time: overrides.maintenance_end_time ?? "05:00",
    health_check_strategy: overrides.health_check_strategy ?? "none",
    health_check_failure_policy: overrides.health_check_failure_policy ?? "mark_failed",
    health_check_grace_period_seconds: overrides.health_check_grace_period_seconds ?? "0",
    health_check_attempt_timeout_seconds: overrides.health_check_attempt_timeout_seconds ?? "0",
    health_check_interval_seconds: overrides.health_check_interval_seconds ?? "0",
    health_check_probe_window_seconds: overrides.health_check_probe_window_seconds ?? "0",
    health_check_http_host: overrides.health_check_http_host ?? "",
    health_check_http_path: overrides.health_check_http_path ?? "/health",
    health_check_http_port: overrides.health_check_http_port ?? "",
    health_check_http_scheme: overrides.health_check_http_scheme ?? "http",
    health_check_http_method: overrides.health_check_http_method ?? "GET",
    health_check_http_expected_status_codes: overrides.health_check_http_expected_status_codes ?? "",
    health_check_tcp_host: overrides.health_check_tcp_host ?? "",
    health_check_tcp_port: overrides.health_check_tcp_port ?? "",
  }
}

function createTracker(): TrackerStatus {
  return {
    id: 1,
    name: "release-tracker",
    enabled: true,
    description: null,
    changelog_policy: undefined,
    primary_changelog_source_key: "image",
    sources: [
      {
        id: 9,
        channel_key: "image",
        channel_type: "container",
        enabled: true,
        channel_config: { image: "ghcr.io/acme/api" },
        release_channels: [{ release_channel_key: "stable", name: "stable", type: "release", enabled: true, last_version: "1.2.3" }],
        channel_rank: 0,
        source_key: "image",
        source_type: "container",
        source_config: { image: "ghcr.io/acme/api" },
        source_rank: 0,
      },
    ],
    interval: 360,
    version_sort_mode: "published_at",
    fetch_limit: 10,
    fetch_timeout: 15,
    fallback_tags: false,
    github_fetch_mode: "rest_first",
    channels: [],
    status: {
      last_check: null,
      last_version: "1.2.3",
      error: null,
      source_count: 1,
      enabled_source_count: 1,
      source_types: ["container"],
    },
  }
}

function renderTargetSection({
  deploymentEnvironmentType = "docker",
  deploymentEnvironment = createDeploymentEnvironment(),
  discoveredTargets,
  selectedTargetRef,
  configuredDiscoveryNamespaces,
  selectedDiscoveryNamespace,
}: {
  deploymentEnvironmentType?: ExecutorFormValues["deployment_environment_type"]
  deploymentEnvironment?: DeploymentEnvironment
  discoveredTargets: RuntimeTargetDiscoveryItem[]
  selectedTargetRef: Record<string, unknown>
  configuredDiscoveryNamespaces?: string[]
  selectedDiscoveryNamespace?: string
}) {
  const onDiscoverTargets = vi.fn()
  const onSelectDiscoveryNamespace = vi.fn()

  function Wrapper() {
    const form = useForm<ExecutorFormValues>({
      defaultValues: createFormValues({ deployment_environment_type: deploymentEnvironmentType }),
    })

    return (
      <Form {...form}>
        <ExecutorSheetTargetSection
          form={form}
          deploymentEnvironmentType={deploymentEnvironmentType}
          selectedDeploymentEnvironment={deploymentEnvironment}
          enabledDeploymentEnvironments={[deploymentEnvironment]}
          discovering={false}
          discoveryMessage={null}
          selectedTargetRef={selectedTargetRef}
          discoveredTargets={discoveredTargets}
          configuredDiscoveryNamespaces={configuredDiscoveryNamespaces}
          selectedDiscoveryNamespace={selectedDiscoveryNamespace}
          onDiscoverTargets={onDiscoverTargets}
          onSelectDiscoveryNamespace={onSelectDiscoveryNamespace}
          onSelectDeploymentEnvironment={vi.fn()}
          onSelectTarget={vi.fn()}
        />
      </Form>
    )
  }

  return {
    onDiscoverTargets,
    onSelectDiscoveryNamespace,
    ...render(<Wrapper />),
  }
}

describe("ExecutorSheet Portainer grouping", () => {
  it("renders the discovered current_image when the target was analyzed before persistence", () => {
    expect(getGroupedBindingServiceOptions({ mode: "ssh_compose", services: [{ service: "api", current_image: "registry.example.test/team/api:1.0" }] } as unknown as ExecutorTargetRef)).toEqual([
      { service: "api", image: "registry.example.test/team/api:1.0" },
    ])
  })
  it("renders kubernetes namespace selector from configured namespaces", () => {
    renderTargetSection({
      deploymentEnvironmentType: "kubernetes",
      deploymentEnvironment: createDeploymentEnvironment({
        type: "kubernetes",
        config: { namespaces: ["apps", "monitoring"] },
      }),
      configuredDiscoveryNamespaces: ["apps", "monitoring"],
      selectedDiscoveryNamespace: "apps",
      discoveredTargets: [],
      selectedTargetRef: {},
    })

    expect(screen.queryByText("executors.discovery.namespace")).not.toBeInTheDocument()
    expect(screen.queryByText("executors.discovery.namespaceHint")).not.toBeInTheDocument()
    expect(screen.getAllByRole("combobox")[1]).toHaveTextContent("apps")
  })

  it("renders kubernetes workloads as one workload-level target with nested containers", () => {
    const kubernetesTarget: RuntimeTargetDiscoveryItem = {
      deployment_environment_type: "kubernetes",
      name: "deployment/worker",
      image: null,
      target_ref: {
        mode: "kubernetes_workload",
        namespace: "apps",
        kind: "Deployment",
        name: "worker",
        services: [
          { service: "worker", image: "ghcr.io/acme/worker:1.0" },
          { service: "sidecar", image: "ghcr.io/acme/sidecar:1.0" },
        ],
        service_count: 2,
      },
    }

    renderTargetSection({
      deploymentEnvironmentType: "kubernetes",
      deploymentEnvironment: createDeploymentEnvironment({ type: "kubernetes", name: "k8s-prod" }),
      configuredDiscoveryNamespaces: ["apps"],
      selectedDiscoveryNamespace: "apps",
      discoveredTargets: [kubernetesTarget],
      selectedTargetRef: kubernetesTarget.target_ref,
    })

    expect(screen.getAllByTestId("executor-grouped-target-detail-group")).toHaveLength(2)
    expect(screen.getAllByText("worker").length).toBeGreaterThan(0)
    expect(screen.getAllByText("sidecar").length).toBeGreaterThan(0)
    expect(screen.queryByText("ghcr.io/acme/sidecar:1.0")).not.toBeInTheDocument()
    expect(screen.queryByText("executors.discovery.kubernetesHint")).not.toBeInTheDocument()
    expect(screen.getByText("executors.sections.discovery")).toBeInTheDocument()
    expect(screen.getByRole("button", { name: "executors.discovery.rebind" })).toBeInTheDocument()
  })

  it("uses selected namespace when discovering kubernetes targets", async () => {
    const { onDiscoverTargets } = renderTargetSection({
      deploymentEnvironmentType: "kubernetes",
      deploymentEnvironment: createDeploymentEnvironment({
        type: "kubernetes",
        config: { namespaces: ["apps"] },
      }),
      configuredDiscoveryNamespaces: ["apps"],
      selectedDiscoveryNamespace: "apps",
      discoveredTargets: [],
      selectedTargetRef: {},
    })

    fireEvent.click(screen.getByRole("button", { name: "executors.actions.discover" }))

    expect(onDiscoverTargets).toHaveBeenCalledTimes(1)
  })

  it("renders helm release app version in target detail grid", () => {
    const helmTarget: RuntimeTargetDiscoveryItem = {
      deployment_environment_type: "kubernetes",
      name: "helm/sample-ci-5-1772603248",
      image: null,
      target_ref: {
        mode: "helm_release",
        namespace: "sample-ci",
        release_name: "sample-ci-5-1772603248",
        chart_name: "sample-ci",
        chart_version: "5.9.17",
        app_version: "2.555.1",
        workloads: [{ kind: "StatefulSet", name: "sample-ci-5-1772603248" }],
        service_count: 1,
      },
    }

    renderTargetSection({
      deploymentEnvironmentType: "kubernetes",
      deploymentEnvironment: createDeploymentEnvironment({ type: "kubernetes", name: "k8s-prod" }),
      configuredDiscoveryNamespaces: ["sample-ci"],
      selectedDiscoveryNamespace: "sample-ci",
      discoveredTargets: [helmTarget],
      selectedTargetRef: helmTarget.target_ref,
    })

    expect(screen.getAllByTestId("executor-target-detail-grid")).toHaveLength(2)
    expect(screen.getAllByText("executors.target.details.appVersion")).toHaveLength(2)
    expect(screen.getAllByText("2.555.1")).toHaveLength(2)
    expect(screen.queryByText("StatefulSet/sample-ci-5-1772603248")).not.toBeInTheDocument()
  })

  it("renders standalone container selections with the simple target detail grid", () => {
    const containerTarget: RuntimeTargetDiscoveryItem = {
      deployment_environment_type: "docker",
      name: "sample-web",
      image: "sample-web:latest",
      target_ref: {
        mode: "container",
        container_name: "sample-web",
        container_id: "abc123",
      },
    }

    renderTargetSection({
      discoveredTargets: [containerTarget],
      selectedTargetRef: containerTarget.target_ref,
    })

    expect(screen.getAllByTestId("executor-target-detail-grid").length).toBeGreaterThan(0)
    expect(screen.getAllByText("sample-web").length).toBeGreaterThan(0)
    expect(screen.getAllByText("abc123").length).toBeGreaterThan(0)
    expect(screen.queryByText("sample-web / abc123")).not.toBeInTheDocument()
    expect(screen.getByRole("button", { name: "executors.discovery.rebind" })).toBeInTheDocument()
    expect(screen.queryByText("Unsupported target")).not.toBeInTheDocument()
  })

  it("renders portainer stacks as one stack-level target with nested service metadata", () => {
    const portainerStackTarget: RuntimeTargetDiscoveryItem = {
      deployment_environment_type: "portainer",
      name: "release-stack",
      image: null,
      target_ref: {
        mode: "portainer_stack",
        endpoint_id: 2,
        stack_id: 11,
        stack_name: "release-stack",
        stack_type: "standalone",
        entrypoint: "stack.yml",
        project_path: "/data/stacks/11",
        services: [
          { service: "api", image: "ghcr.io/acme/api:1.0" },
          { service: "worker", image: "ghcr.io/acme/worker:1.0" },
        ],
        service_count: 2,
      },
    }

    renderTargetSection({
      deploymentEnvironmentType: "portainer",
      deploymentEnvironment: createDeploymentEnvironment({ type: "portainer", name: "portainer-prod" }),
      discoveredTargets: [portainerStackTarget],
      selectedTargetRef: portainerStackTarget.target_ref,
    })

    expect(screen.getAllByTestId("executor-grouped-target-detail-group")).toHaveLength(2)
    expect(screen.getAllByText("release-stack").length).toBeGreaterThan(0)
    expect(screen.getAllByText("11").length).toBeGreaterThan(0)
    expect(screen.queryByText("release-stack #11")).not.toBeInTheDocument()
    expect(screen.getAllByText("api").length).toBeGreaterThan(0)
    expect(screen.getAllByText("worker").length).toBeGreaterThan(0)
    expect(screen.queryByText("ghcr.io/acme/api:1.0")).not.toBeInTheDocument()
    expect(screen.getByRole("button", { name: "executors.discovery.rebind" })).toBeInTheDocument()
  })

  it("renders compose projects as one project-level target with nested services", () => {
    const composeTarget: RuntimeTargetDiscoveryItem = {
      deployment_environment_type: "podman",
      name: "sample-worker",
      image: "docker.io/example/worker-agent:trixie",
      target_ref: {
        mode: "docker_compose",
        project: "sample-worker",
        working_dir: "/data/podman/sample-worker",
        config_files: ["podman-compose.yaml"],
        services: [
          { service: "sample-worker", image: "docker.io/example/worker-agent:trixie", replica_count: 1 },
        ],
        service_count: 1,
      },
    }

    renderTargetSection({
      deploymentEnvironmentType: "podman",
      deploymentEnvironment: createDeploymentEnvironment({ type: "podman", name: "dev-socket" }),
      discoveredTargets: [composeTarget],
      selectedTargetRef: composeTarget.target_ref,
    })

    expect(screen.getAllByTestId("executor-grouped-target-detail-group")).toHaveLength(2)
    expect(screen.getAllByText("sample-worker").length).toBeGreaterThan(0)
    expect(screen.getAllByText("Podman Compose project").length).toBeGreaterThan(0)
    expect(screen.getAllByText("docker.io/example/worker-agent:trixie").length).toBeGreaterThan(0)
    expect(screen.queryByTestId("executor-target-detail-grid")).not.toBeInTheDocument()
    expect(screen.getByRole("button", { name: "executors.discovery.rebind" })).toBeInTheDocument()
  })

  it("keeps docker compose wording for docker runtime compose projects", () => {
    const composeTarget: RuntimeTargetDiscoveryItem = {
      deployment_environment_type: "docker",
      name: "release-stack",
      image: null,
      target_ref: {
        mode: "docker_compose",
        project: "release-stack",
        working_dir: "/srv/release-stack",
        config_files: ["compose.yaml"],
        services: [
          { service: "api", image: "ghcr.io/acme/api:1.0", replica_count: 1 },
        ],
        service_count: 1,
      },
    }

    renderTargetSection({
      deploymentEnvironmentType: "docker",
      deploymentEnvironment: createDeploymentEnvironment({ type: "docker", name: "docker-prod" }),
      discoveredTargets: [composeTarget],
      selectedTargetRef: composeTarget.target_ref,
    })

    expect(screen.getAllByText("Docker Compose project").length).toBeGreaterThan(0)
    expect(screen.queryByText("Podman Compose project")).not.toBeInTheDocument()
  })

  it("reuses grouped binding rows for portainer stacks with discovered services", () => {
    const tracker = createTracker()

    function Wrapper() {
      const form = useForm<ExecutorFormValues>({
        defaultValues: createFormValues({ deployment_environment_type: "portainer" }),
      })

      return (
        <Form {...form}>
          <ExecutorSheetBindingSection
            form={form}
            trackers={[tracker]}
            isContainerRuntime={false}
            trackerName=""
            effectiveTrackerSourceId=""
            selectedTrackerBindableSources={[]}
            scopedReleaseChannels={[]}
            deploymentEnvironmentType="portainer"
            selectedTargetRef={{
              mode: "portainer_stack",
              endpoint_id: 2,
              stack_id: 11,
              stack_name: "release-stack",
              stack_type: "standalone",
              services: [
                { service: "api", image: "ghcr.io/acme/api:1.0" },
                { service: "worker", image: "ghcr.io/acme/worker:1.0" },
              ],
              service_count: 2,
            }}
            serviceBindings={[
              {
                service: "api",
                tracker_name: "release-tracker",
                tracker_source_id: "9",
                channel_name: "stable",
              },
            ]}
            onAddServiceBinding={vi.fn()}
            onUpdateServiceBinding={vi.fn()}
            onRemoveServiceBinding={vi.fn()}
            onSelectTracker={vi.fn()}
            onSelectTrackerSource={vi.fn()}
            onSelectChannel={vi.fn()}
          />
        </Form>
      )
    }

    render(<Wrapper />)

    expect(screen.queryByText("executors.binding.groupedTargetHint")).not.toBeInTheDocument()
    expect(screen.queryByText("executors.binding.serviceBindingGroupHint")).not.toBeInTheDocument()
    expect(screen.getAllByText("api").length).toBeGreaterThan(0)
    expect(screen.queryByText("worker")).not.toBeInTheDocument()
    expect(screen.queryByText("ghcr.io/acme/api:1.0")).not.toBeInTheDocument()
    expect(screen.getByRole("button", { name: "executors.binding.addServiceBinding" })).toBeEnabled()
  })

  it.each(["docker", "portainer"] as const)("shows an unavailable target instead of a stable fallback for %s", (deploymentEnvironmentType) => {
    const tracker = createTracker()
    tracker.sources[0].release_channels = [
      ...(tracker.sources[0].release_channels ?? []),
      { release_channel_key: "image-dev", name: "prerelease", enabled: true, include_pattern: ".*dev.*" },
    ]
    const binding = { service: "frontend", tracker_name: tracker.name, tracker_source_id: "9", channel_name: "prerelease" }
    const currentImage = "ghcr.io/acme/api:3.6.0-dev-abc123"
    render(
      <ExecutorSheetReviewSection
        reviewItems={[]}
        trackers={[tracker]}
        serviceBindings={deploymentEnvironmentType === "portainer" ? [binding] : []}
        singleContainerBinding={binding}
        singleContainerCurrentImage={currentImage}
        deploymentEnvironmentType={deploymentEnvironmentType}
        selectedTargetRef={deploymentEnvironmentType === "docker"
          ? { mode: "container", container_name: "frontend" }
          : { mode: "portainer_stack", endpoint_id: 2, stack_id: 11, stack_name: "stack", stack_type: "standalone", services: [{ service: "frontend", image: currentImage }], service_count: 1 }}
        imageSelectionMode="replace_tag_on_current_image"
        imageReferenceMode="tag"
        validationMessage={null}
      />,
    )
    expect(screen.getByText("executors.review.targetVersionUnavailable")).toBeInTheDocument()
    expect(screen.getByText(currentImage)).toBeInTheDocument()
    expect(screen.queryByText("ghcr.io/acme/api:1.2.3")).not.toBeInTheDocument()
    expect(screen.queryByText("executors.review.targetImageDeferred")).not.toBeInTheDocument()
  })

  it.each(["portainer", "kubernetes"] as const)("renders %s review service bindings and shared image changes", (deploymentEnvironmentType) => {
    render(
      <ExecutorSheetReviewSection
        reviewItems={[
          { label: "executors.review.name", value: "portainer-executor" },
          { label: "executors.review.serviceBindings", value: "api → release-tracker / stable" },
        ]}
        trackers={[createTracker()]}
        serviceBindings={[
          {
            service: "api",
            tracker_name: "release-tracker",
            tracker_source_id: "9",
            channel_name: "stable",
          },
        ]}
        deploymentEnvironmentType={deploymentEnvironmentType}
        selectedTargetRef={deploymentEnvironmentType === "kubernetes" ? {
          mode: "kubernetes_workload", namespace: "apps", kind: "Deployment", name: "service-a",
          services: [{service: "api", image: "ghcr.io/acme/api:1.0"}], service_count: 1,
        } : {
          mode: "portainer_stack", endpoint_id: 2, stack_id: 11, stack_name: "release-stack", stack_type: "standalone",
          services: [{ service: "api", image: "ghcr.io/acme/api:1.0" }], service_count: 1,
        }}
        imageSelectionMode="use_tracker_image_and_tag"
        imageReferenceMode="tag"
        validationMessage={null}
      />,
    )

    expect(screen.getByRole("group", {name: "api"})).toBeVisible()
    expect(screen.getByText("executors.review.imageChanges")).toBeInTheDocument()
    expect(screen.getByText("ghcr.io/acme/api:1.0")).toBeInTheDocument()
    expect(screen.getByText("ghcr.io/acme/api:1.2.3")).toBeInTheDocument()
    expect(screen.getByText("1.2.3")).toBeInTheDocument()
    expect(screen.queryByText("Maintenance window: Asia/Shanghai, 01:00–02:00.")).not.toBeInTheDocument()
    expect(screen.queryByText("release-stack #11")).not.toBeInTheDocument()
    expect(screen.getByText("release-tracker")).toBeInTheDocument()
    expect(screen.getByText("正式版")).toBeInTheDocument()
  })

  it.each(["portainer", "kubernetes"] as const)("uses live %s images in review without mutating the target", (deploymentEnvironmentType) => {
    const target = deploymentEnvironmentType === "kubernetes" ? {
      mode: "kubernetes_workload", namespace: "apps", kind: "Deployment", name: "app",
      services: [{ service: "api", image: "ghcr.io/acme/api:stale" }],
    } : {
      mode: "portainer_stack", endpoint_id: 2, stack_id: 11, stack_name: "stack", stack_type: "standalone",
      services: [{ service: "api", image: "ghcr.io/acme/api:stale" }],
    }
    const original = structuredClone(target)
    const liveImage = "ghcr.io/acme/api@sha256:" + "a".repeat(64)
    const props = {
      reviewItems: [], trackers: [createTracker()],
      serviceBindings: [{service: "api", tracker_name: "release-tracker", tracker_source_id: "9", channel_name: "stable"}],
      deploymentEnvironmentType, selectedTargetRef: target, imageSelectionMode: "use_tracker_image_and_tag" as const,
      imageReferenceMode: "tag" as const, validationMessage: null,
    }
    const { rerender } = render(<ExecutorSheetReviewSection {...props} currentImages={{api: liveImage}} />)
    expect(screen.getByText(liveImage)).toBeInTheDocument()
    expect(screen.queryByText("ghcr.io/acme/api:stale")).not.toBeInTheDocument()
    expect(target).toEqual(original)
    rerender(<ExecutorSheetReviewSection {...props} currentImages={{}} />)
    expect(screen.queryByText(liveImage)).not.toBeInTheDocument()
    expect(screen.queryByText("ghcr.io/acme/api:stale")).not.toBeInTheDocument()
  })
})
