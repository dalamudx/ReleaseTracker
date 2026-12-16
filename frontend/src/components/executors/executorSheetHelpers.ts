import type { TFunction } from "i18next"
import { READINESS_FIELDS } from "@/lib/readiness"

import type {
    ContainerExecutorTargetRef,
    DockerComposeExecutorTargetRef,
    ExecutorConfig,
    HealthCheckFailurePolicy,
    HealthCheckHttpConfig,
    HealthCheckProfile,
    HealthCheckStrategy,
    HelmReleaseExecutorTargetRef,
    ExecutorServiceBinding,
    ExecutorTargetRef,
    ExecutorUpdateMode,
    ImageReferenceMode,
    ImageSelectionMode,
    PortainerStackExecutorTargetRef,
    ReleaseChannelInput,
    DeploymentEnvironment,
    RuntimeTargetDiscoveryItem,
    DeploymentEnvironmentType,
    TrackerStatus,
} from "@/api/types"

export interface ExecutorFormValues {
    name: string
    deployment_environment_type: DeploymentEnvironmentType
    deployment_environment_id: string
    tracker_name: string
    tracker_source_id: string
    channel_name: string
    enabled: boolean
    update_mode: ExecutorUpdateMode
    auto_update_policy?: ExecutorConfig["auto_update_policy"]
    image_selection_mode: ImageSelectionMode
    image_reference_mode: ImageReferenceMode
    allow_never_pull_override: boolean
    description: string
    maintenance_timezone: string
    maintenance_days: string[]
    maintenance_start_time: string
    maintenance_end_time: string
    // Health check profile. Strings for form inputs so the wizard can
    // round-trip through <input type="number"> without fighting React
    // Hook Form defaults; parsed back to integers when the payload is
    // built.
    health_check_notify_result?: boolean
    health_check_readiness_enabled?: boolean
    health_check_use_system_readiness_defaults?: boolean
    health_check_readiness_timeout_seconds?: string
    health_check_readiness_interval_seconds?: string
    health_check_readiness_attempt_timeout_seconds?: string
    health_check_readiness_stable_seconds?: string
    health_check_strategy: HealthCheckStrategy
    health_check_failure_policy: HealthCheckFailurePolicy
    health_check_grace_period_seconds: string
    health_check_attempt_timeout_seconds: string
    health_check_interval_seconds: string
    health_check_probe_window_seconds: string
    health_check_http_host: string
    health_check_http_path: string
    health_check_http_port: string
    health_check_http_scheme: "http" | "https"
    health_check_http_method: "GET" | "HEAD"
    health_check_http_expected_status_codes: string
    health_check_tcp_host: string
    health_check_tcp_port: string
}

export type StepKey = "target" | "binding" | "policy" | "review"
export type ExecutorImplicitSubmitAction = "next" | "ignore"

export interface ExecutorReviewItem {
    label: string
    value: string
}

export interface ExecutorTargetDetailItem {
    label: string
    value: string
}

export interface ExecutorTargetDisplay {
    kind: "container" | "kubernetes" | "kubernetes_workload" | "helm_release" | "portainer_stack" | "docker_compose" | "ssh_compose"
    title: string
    subtitle: string | null
    summary: string
    badges: string[]
    details: ExecutorTargetDetailItem[]
    cardDetails?: ExecutorTargetDetailItem[]
    groupedServices?: ExecutorGroupedServiceOption[]
}

export interface ExecutorDiscoverySingleTargetGroup {
    kind: "single_target"
    key: string
    target: RuntimeTargetDiscoveryItem
}

export interface ExecutorServiceBindingFormValue {
    service: string
    tracker_name: string
    tracker_source_id: string
    channel_name: string
}

export interface ExecutorGroupedServiceOption {
    service: string
    image: string | null
}

export interface ExecutorReviewImageChange {
    service: string
    sourceImage: string
    targetImage: string
    targetVersion: string | null
    deployAlias?: string | null
}

export type ExecutorDiscoveryTargetGroup = ExecutorDiscoverySingleTargetGroup

export const STEP_ORDER: StepKey[] = ["target", "binding", "policy", "review"]

export function getExecutorImplicitSubmitAction(step: StepKey): ExecutorImplicitSubmitAction {
    return step === "review" ? "ignore" : "next"
}

export function runExecutorImplicitSubmitAction(
    step: StepKey,
    handlers: {
        onNext: () => void
    },
) {
    if (getExecutorImplicitSubmitAction(step) === "next") {
        handlers.onNext()
    }
}

export const DAY_OPTIONS = [
    { value: "0", labelKey: "executors.days.monday" },
    { value: "1", labelKey: "executors.days.tuesday" },
    { value: "2", labelKey: "executors.days.wednesday" },
    { value: "3", labelKey: "executors.days.thursday" },
    { value: "4", labelKey: "executors.days.friday" },
    { value: "5", labelKey: "executors.days.saturday" },
    { value: "6", labelKey: "executors.days.sunday" },
] as const

export const EMPTY_TARGET_REF: ExecutorTargetRef = {}

type TrackerSource = TrackerStatus["sources"][number]

export function isContainerTrackerSourceType(sourceType: TrackerSource["source_type"] | undefined): boolean {
    return sourceType === "container"
}

export function isHelmTrackerSourceType(sourceType: TrackerSource["source_type"] | undefined): boolean {
    return sourceType === "helm"
}

export function hasEnabledReleaseChannel(source: TrackerSource): boolean {
    return (source.release_channels ?? []).some((channel) => channel.enabled)
}

export function isBindableTrackerSource(source: TrackerSource): boolean {
    return (isContainerTrackerSourceType(source.source_type) || isHelmTrackerSourceType(source.source_type)) && source.enabled && hasEnabledReleaseChannel(source)
}

export function isTrackerSourceCompatibleWithTarget(source: TrackerSource, targetRef: ExecutorTargetRef): boolean {
    return isHelmReleaseTarget(targetRef)
        ? isHelmTrackerSourceType(source.source_type)
        : isContainerTrackerSourceType(source.source_type)
}

export function getTrackerBindableSources(tracker: TrackerStatus | null, targetRef: ExecutorTargetRef = EMPTY_TARGET_REF): TrackerSource[] {
    if (!tracker) {
        return []
    }

    return tracker.sources.filter((source) => isBindableTrackerSource(source) && isTrackerSourceCompatibleWithTarget(source, targetRef))
}

export function getConfiguredKubernetesNamespaces(deploymentEnvironment: DeploymentEnvironment | null) {
    if (deploymentEnvironment?.type !== "kubernetes") {
        return []
    }

    const configuredNamespaces = deploymentEnvironment.config.namespaces
    if (Array.isArray(configuredNamespaces)) {
        const namespaces = configuredNamespaces
            .filter((namespace): namespace is string => typeof namespace === "string" && namespace.trim().length > 0)
            .map((namespace) => namespace.trim())
        if (namespaces.length > 0) {
            return [...new Set(namespaces)]
        }
    }

    const configuredNamespace = deploymentEnvironment.config.namespace
    if (typeof configuredNamespace === "string" && configuredNamespace.trim().length > 0) {
        return [configuredNamespace.trim()]
    }

    return []
}

export function buildExecutorTargetDiscoveryParams(
    deploymentEnvironment: DeploymentEnvironment,
    namespace: string,
) {
    return deploymentEnvironment.type === "kubernetes" ? { namespace } : undefined
}

export function filterTrackersWithBindableSources(trackers: TrackerStatus[], targetRef: ExecutorTargetRef = EMPTY_TARGET_REF): TrackerStatus[] {
    return trackers.filter((tracker) => getTrackerBindableSources(tracker, targetRef).length > 0)
}

export function buildDeploymentEnvironmentOptions(
    currentDeploymentEnvironment: DeploymentEnvironment | null,
    enabledDeploymentEnvironments: DeploymentEnvironment[],
): DeploymentEnvironment[] {
    if (!currentDeploymentEnvironment || currentDeploymentEnvironment.enabled) {
        return enabledDeploymentEnvironments
    }

    return [
        currentDeploymentEnvironment,
        ...enabledDeploymentEnvironments.filter((connection) => connection.id !== currentDeploymentEnvironment.id),
    ]
}

export function buildTrackerSourceOptions(
    currentBindableSource: TrackerSource | null,
    selectedTrackerBindableSources: TrackerSource[],
): TrackerSource[] {
    if (!currentBindableSource || currentBindableSource.enabled) {
        return selectedTrackerBindableSources
    }

    return [
        currentBindableSource,
        ...selectedTrackerBindableSources.filter((source) => source.id !== currentBindableSource.id),
    ]
}

export function buildScopedReleaseChannels(
    selectedBindableSource: TrackerSource | null,
    channelName: string,
): ReleaseChannelInput[] {
    const releaseChannels = selectedBindableSource?.release_channels ?? []
    const enabledChannels = releaseChannels.filter((channel) => channel.enabled)
    const currentChannel = releaseChannels.find((channel) => channel.name === channelName) ?? null

    if (!currentChannel || currentChannel.enabled) {
        return enabledChannels
    }

    return [
        currentChannel,
        ...enabledChannels.filter((channel) => channel.release_channel_key !== currentChannel.release_channel_key),
    ]
}

interface BuildExecutorReviewItemsParams {
    values: ExecutorFormValues
    t: TFunction
    selectedDeploymentEnvironment: DeploymentEnvironment | null
    selectedBindableSource: TrackerSource | null
    selectedTargetRef: ExecutorTargetRef
    serviceBindings?: ExecutorServiceBindingFormValue[]
}

interface GetExecutorValidationMessageParams {
    values: ExecutorFormValues
    t: TFunction
    selectedDeploymentEnvironment: DeploymentEnvironment | null
    isContainerRuntime: boolean
    selectedTracker: TrackerStatus | null
    selectedTrackerBindableSources: TrackerSource[]
    trackerSourceId: string
    selectedBindableSource: TrackerSource | null
    selectedTargetRef: ExecutorTargetRef
}

interface GetExecutorTargetValidationMessageParams {
    values: ExecutorFormValues
    t: TFunction
    selectedDeploymentEnvironment: DeploymentEnvironment | null
    selectedTargetRef: ExecutorTargetRef
}

interface GetExecutorBindingValidationMessageParams {
    values: ExecutorFormValues
    t: TFunction
    selectedDeploymentEnvironment: DeploymentEnvironment | null
    isContainerRuntime: boolean
    selectedTracker: TrackerStatus | null
    selectedTrackerBindableSources: TrackerSource[]
    trackerSourceId: string
    selectedBindableSource: TrackerSource | null
}

interface GetExecutorServiceBindingValidationMessageParams {
    bindings: ExecutorServiceBindingFormValue[]
    trackers: TrackerStatus[]
    t: TFunction
}

function stringifyTargetValue(value: unknown): string {
    return typeof value === "string" && value.trim().length > 0 ? value.trim() : ""
}

export function isPortainerStackTarget(
    targetRef: ExecutorTargetRef,
): targetRef is PortainerStackExecutorTargetRef {
    return targetRef.mode === "portainer_stack"
}

export function isDockerComposeTarget(
    targetRef: ExecutorTargetRef,
): targetRef is DockerComposeExecutorTargetRef {
    return targetRef.mode === "docker_compose"
}

export function isKubernetesTarget(deploymentEnvironmentType: DeploymentEnvironmentType): boolean {
    return deploymentEnvironmentType === "kubernetes"
}

export function isKubernetesWorkloadTarget(targetRef: ExecutorTargetRef): boolean {
    return targetRef.mode === "kubernetes_workload"
}

export function isHelmReleaseTarget(targetRef: ExecutorTargetRef): targetRef is HelmReleaseExecutorTargetRef {
    return targetRef.mode === "helm_release"
}

export function usesGroupedServiceBindings(targetRef: ExecutorTargetRef): boolean {
    return targetRef.mode === "ssh_compose" || isPortainerStackTarget(targetRef) || isDockerComposeTarget(targetRef) || isKubernetesWorkloadTarget(targetRef)
}

export function getSingleContainerCurrentImage(
    deploymentEnvironmentType: DeploymentEnvironment["type"],
    targetRef: (ExecutorTargetRef & { image?: unknown }) | null | undefined,
): string | null {
    if (!targetRef || (deploymentEnvironmentType !== "docker" && deploymentEnvironmentType !== "podman")) {
        return null
    }

    if (usesGroupedServiceBindings(targetRef) || isHelmReleaseTarget(targetRef) || !hasContainerRuntimeTarget(targetRef)) {
        return null
    }

    const image = targetRef.image
    return typeof image === "string" && image.trim().length > 0 ? image.trim() : null
}

export function normalizeExecutorServiceKey(service: string): string {
    return service.trim().toLowerCase()
}

export function getPortainerStackServiceOptions(targetRef: ExecutorTargetRef): ExecutorGroupedServiceOption[] {
    if (!usesGroupedServiceBindings(targetRef) || !Array.isArray(targetRef.services)) {
        return []
    }

    const seenServices = new Set<string>()
    const options: ExecutorGroupedServiceOption[] = []

    targetRef.services.forEach((item) => {
        if (!item || typeof item !== "object") {
            return
        }

        const service = stringifyTargetValue((item as { service?: unknown }).service)
        if (!service) {
            return
        }

        const normalizedService = normalizeExecutorServiceKey(service)
        if (seenServices.has(normalizedService)) {
            return
        }

        seenServices.add(normalizedService)
        const image = stringifyTargetValue((item as { image?: unknown }).image)
            || stringifyTargetValue((item as { current_image?: unknown }).current_image)
            || null
        options.push({ service, image })
    })

    return options
}

export function getGroupedBindingServiceOptions(
    targetRef: ExecutorTargetRef,
): ExecutorGroupedServiceOption[] {
    return getPortainerStackServiceOptions(targetRef)
}

export function isEquivalentPortainerStackTarget(
    left: ExecutorTargetRef,
    right: ExecutorTargetRef,
): boolean {
    if (!isPortainerStackTarget(left) || !isPortainerStackTarget(right)) {
        return false
    }

    return left.endpoint_id === right.endpoint_id
        && left.stack_id === right.stack_id
        && left.stack_name.trim() === right.stack_name.trim()
        && left.stack_type.trim().toLowerCase() === right.stack_type.trim().toLowerCase()
}

export function isEquivalentDockerComposeTarget(
    left: ExecutorTargetRef,
    right: ExecutorTargetRef,
): boolean {
    if (!isDockerComposeTarget(left) || !isDockerComposeTarget(right)) {
        return false
    }

    const leftProject = left.project.trim()
    const rightProject = right.project.trim()
    if (!leftProject || leftProject !== rightProject) {
        return false
    }

    const leftWorkingDir = typeof left.working_dir === "string" ? left.working_dir.trim() : ""
    const rightWorkingDir = typeof right.working_dir === "string" ? right.working_dir.trim() : ""
    if (leftWorkingDir && rightWorkingDir) {
        return leftWorkingDir === rightWorkingDir
    }

    return true
}

export function mergeDockerComposeTargetRef(
    discoveredTargetRef: ExecutorTargetRef,
    currentTargetRef: ExecutorTargetRef,
): ExecutorTargetRef {
    if (!isDockerComposeTarget(discoveredTargetRef) || !isDockerComposeTarget(currentTargetRef)) {
        return discoveredTargetRef
    }

    const mergedTargetRef: DockerComposeExecutorTargetRef = { ...discoveredTargetRef }
    const discoveredWorkingDir = stringifyTargetValue(discoveredTargetRef.working_dir)
    const currentWorkingDir = stringifyTargetValue(currentTargetRef.working_dir)
    if (!discoveredWorkingDir && currentWorkingDir) {
        mergedTargetRef.working_dir = currentTargetRef.working_dir
    }

    const discoveredConfigFiles = Array.isArray(discoveredTargetRef.config_files)
        ? discoveredTargetRef.config_files.filter((item): item is string => typeof item === "string" && item.trim().length > 0)
        : []
    const currentConfigFiles = Array.isArray(currentTargetRef.config_files)
        ? currentTargetRef.config_files.filter((item): item is string => typeof item === "string" && item.trim().length > 0)
        : []
    if (discoveredConfigFiles.length === 0 && currentConfigFiles.length > 0) {
        mergedTargetRef.config_files = currentTargetRef.config_files
    }

    return mergedTargetRef
}

export function getAutoSelectedTrackerSourceId(selectedTrackerBindableSources: TrackerSource[]): string {
    if (selectedTrackerBindableSources.length !== 1) {
        return ""
    }

    const onlySourceId = selectedTrackerBindableSources[0].id
    return onlySourceId == null ? "" : String(onlySourceId)
}

export function buildExecutorServiceBindingValues(
    config: ExecutorConfig,
    trackers: TrackerStatus[],
): ExecutorServiceBindingFormValue[] {
    return (config.service_bindings ?? []).map((binding) => {
        const tracker = trackers.find((candidate) => candidate.sources.some((source) => source.id === binding.tracker_source_id)) ?? null

        return {
            service: binding.service,
            tracker_name: tracker?.name ?? "",
            tracker_source_id: String(binding.tracker_source_id),
            channel_name: binding.channel_name,
        }
    })
}

export function buildExecutorServiceBindingsPayload(
    bindings: ExecutorServiceBindingFormValue[],
    trackers: TrackerStatus[],
): ExecutorServiceBinding[] {
    return bindings.map((binding) => {
        const { effectiveTrackerSourceId } = resolveExecutorServiceBinding(binding, trackers)

        return {
            service: normalizeExecutorServiceKey(binding.service),
            tracker_source_id: Number(effectiveTrackerSourceId),
            channel_name: binding.channel_name,
        }
    })
}

export function resolveExecutorServiceBinding(
    binding: ExecutorServiceBindingFormValue,
    trackers: TrackerStatus[],
): {
    selectedTracker: TrackerStatus | null
    allTrackerContainerSources: TrackerSource[]
    selectedTrackerBindableSources: TrackerSource[]
    effectiveTrackerSourceId: string
    selectedBindableSource: TrackerSource | null
    trackerSourceOptions: TrackerSource[]
    scopedReleaseChannels: ReleaseChannelInput[]
} {
    const selectedTracker = trackers.find((tracker) => tracker.name === binding.tracker_name) ?? null
    const allTrackerContainerSources = (selectedTracker?.sources ?? []).filter((source) => isContainerTrackerSourceType(source.source_type))
    const selectedTrackerBindableSources = getTrackerBindableSources(selectedTracker)
    const effectiveTrackerSourceId = binding.tracker_source_id || getAutoSelectedTrackerSourceId(selectedTrackerBindableSources)
    const selectedBindableSource = allTrackerContainerSources.find((source) => String(source.id) === effectiveTrackerSourceId) ?? null

    return {
        selectedTracker,
        allTrackerContainerSources,
        selectedTrackerBindableSources,
        effectiveTrackerSourceId,
        selectedBindableSource,
        trackerSourceOptions: buildTrackerSourceOptions(selectedBindableSource, selectedTrackerBindableSources),
        scopedReleaseChannels: buildScopedReleaseChannels(selectedBindableSource, binding.channel_name),
    }
}

function getReleaseChannelStoredVersion(channel: ReleaseChannelInput | undefined): string | null {
    if (!channel) {
        return null
    }

    const version = channel.deploy_alias
        ?? (channel as { last_version?: unknown; latest_version?: unknown; current_version?: unknown }).last_version
        ?? (channel as { last_version?: unknown; latest_version?: unknown; current_version?: unknown }).latest_version
        ?? (channel as { last_version?: unknown; latest_version?: unknown; current_version?: unknown }).current_version

    return typeof version === "string" && version.trim().length > 0 ? version.trim() : null
}

function getReleaseChannelDisplayVersion(channel: ReleaseChannelInput | undefined): string | null {
    const displayVersion = channel?.display_version
    return typeof displayVersion === "string" && displayVersion.trim().length > 0
        ? displayVersion.trim()
        : getReleaseChannelStoredVersion(channel)
}

function getReleaseChannelStoredDigest(channel: ReleaseChannelInput | undefined): string | null {
    const digest = channel?.digest
    return typeof digest === "string" && digest.trim().length > 0 ? digest.trim() : null
}

export function resolveExecutorBindingTargetVersion(
    binding: ExecutorServiceBindingFormValue,
    trackers: TrackerStatus[],
): string | null {
    const { selectedBindableSource } = resolveExecutorServiceBinding(binding, trackers)
    const matchedChannel = (selectedBindableSource?.release_channels ?? []).find((channel) => channel.name === binding.channel_name && channel.enabled)
    // The tracker-wide latest version can belong to another source or channel.
    // Missing scoped data must remain unknown, not become a stable image target.
    return getReleaseChannelStoredVersion(matchedChannel)
}

export function resolveExecutorBindingTargetDigest(
    binding: ExecutorServiceBindingFormValue,
    trackers: TrackerStatus[],
): string | null {
    const { selectedBindableSource } = resolveExecutorServiceBinding(binding, trackers)
    const matchedChannel = (selectedBindableSource?.release_channels ?? []).find((channel) => channel.name === binding.channel_name)
    return getReleaseChannelStoredDigest(matchedChannel)
}

function stripExecutorImageReference(image: string): string {
    let baseImage = image.trim()
    if (baseImage.includes("@")) {
        baseImage = baseImage.split("@", 1)[0]
    }

    const lastSlash = baseImage.lastIndexOf("/")
    const lastColon = baseImage.lastIndexOf(":")
    if (lastColon > lastSlash) {
        baseImage = baseImage.slice(0, lastColon)
    }

    return baseImage
}

export function buildExecutorImageTargetValue(
    image: string,
    targetVersion: string,
): string {
    return `${stripExecutorImageReference(image)}:${targetVersion}`
}

function buildExecutorImageTargetPreviewValue(
    image: string,
    targetVersion: string,
    targetDigest: string | null,
    imageReferenceMode: ImageReferenceMode,
): string {
    const baseImage = stripExecutorImageReference(image)
    if (imageReferenceMode === "digest" && targetDigest) {
        return `${baseImage}@${targetDigest}`
    }
    return `${baseImage}:${targetVersion}`
}

function normalizeExecutorImageRegistry(registry: string): string {
    let normalized = registry.trim().replace(/\/+$/u, "")
    if (normalized.startsWith("https://")) {
        normalized = normalized.slice("https://".length)
    } else if (normalized.startsWith("http://")) {
        normalized = normalized.slice("http://".length)
    }
    return normalized.replace(/\/+$/u, "")
}

function executorImageHasExplicitRegistry(image: string): boolean {
    const [firstComponent] = image.split("/", 1)
    return firstComponent.includes(".") || firstComponent.includes(":") || firstComponent === "localhost"
}

export function buildExecutorTrackerImageBase(sourceConfig: Record<string, unknown> | undefined): string {
    const image = typeof sourceConfig?.image === "string" ? sourceConfig.image.trim().replace(/^\/+|\/+$/gu, "") : ""
    if (!image) {
        return ""
    }

    const registry = typeof sourceConfig?.registry === "string" ? normalizeExecutorImageRegistry(sourceConfig.registry) : ""
    if (!registry || executorImageHasExplicitRegistry(image)) {
        return image
    }
    if (registry === "registry-1.docker.io" || registry === "docker.io") {
        return `docker.io/${image}`
    }
    return `${registry}/${image}`
}

export function buildExecutorReviewImageChanges({
    targetDisplay,
    serviceBindings,
    trackers,
    imageSelectionMode,
    imageReferenceMode,
    singleContainerBinding,
    singleContainerCurrentImage,
}: {
    targetDisplay: ExecutorTargetDisplay
    serviceBindings: ExecutorServiceBindingFormValue[]
    trackers: TrackerStatus[]
    imageSelectionMode: ImageSelectionMode
    imageReferenceMode: ImageReferenceMode
    singleContainerBinding?: ExecutorServiceBindingFormValue | null
    singleContainerCurrentImage?: string | null
}): ExecutorReviewImageChange[] {
    if (targetDisplay.groupedServices) {
        if (serviceBindings.length === 0) {
            return []
        }

        return serviceBindings.map((binding) => {
            const sourceImage = targetDisplay.groupedServices?.find((item) => normalizeExecutorServiceKey(item.service) === normalizeExecutorServiceKey(binding.service))?.image ?? "-"
            const { selectedBindableSource } = resolveExecutorServiceBinding(binding, trackers)
            const deployAlias = resolveExecutorBindingTargetVersion(binding, trackers)
            const targetVersion = getReleaseChannelDisplayVersion((selectedBindableSource?.release_channels ?? []).find(
                (channel) => channel.name === binding.channel_name && channel.enabled,
            ))
            const targetDigest = resolveExecutorBindingTargetDigest(binding, trackers)
            const trackerImage = buildExecutorTrackerImageBase(selectedBindableSource?.source_config)
            const targetBaseImage = imageSelectionMode === "use_tracker_image_and_tag" ? trackerImage : sourceImage
            const targetImage = deployAlias && targetBaseImage && targetBaseImage !== "-"
                ? buildExecutorImageTargetPreviewValue(targetBaseImage, deployAlias, targetDigest, imageReferenceMode)
                : ""

            return {
                service: binding.service,
                sourceImage,
                targetImage,
                targetVersion,
                ...(deployAlias !== targetVersion ? { deployAlias } : {}),
            }
        })
    }

    const sourceImage = singleContainerCurrentImage?.trim() ?? ""
    if (!singleContainerBinding || !sourceImage) {
        return []
    }

    const { selectedBindableSource } = resolveExecutorServiceBinding(singleContainerBinding, trackers)
    const deployAlias = resolveExecutorBindingTargetVersion(singleContainerBinding, trackers)
    const targetVersion = getReleaseChannelDisplayVersion((selectedBindableSource?.release_channels ?? []).find(
        (channel) => channel.name === singleContainerBinding.channel_name && channel.enabled,
    ))
    const targetDigest = resolveExecutorBindingTargetDigest(singleContainerBinding, trackers)
    const trackerImage = buildExecutorTrackerImageBase(selectedBindableSource?.source_config)
    const targetBaseImage = imageSelectionMode === "use_tracker_image_and_tag" ? trackerImage : sourceImage
    const targetImage = deployAlias && targetBaseImage
        ? buildExecutorImageTargetPreviewValue(targetBaseImage, deployAlias, targetDigest, imageReferenceMode)
        : ""

    return [
        {
            service: singleContainerBinding.service,
            sourceImage,
            targetImage,
            targetVersion,
            ...(deployAlias !== targetVersion ? { deployAlias } : {}),
        },
    ]
}

function shortenContainerId(value: string): string {
    return value.length > 12 ? value.slice(0, 12) : value
}

function getTargetKindLabel(kind: ExecutorTargetDisplay["kind"], t: TFunction, deploymentEnvironmentType?: DeploymentEnvironmentType): string {
    if (kind === "docker_compose" && deploymentEnvironmentType === "podman") {
        const podmanComposeKey = "executors.target.kind.podman_compose"
        const translated = t(podmanComposeKey)

        return translated !== podmanComposeKey ? translated : "Podman Compose project"
    }

    const key = `executors.target.kind.${kind}`
    const translated = t(key)

    if (translated !== key) {
        return translated
    }

    if (kind === "kubernetes") {
        return "Kubernetes workload"
    }

    if (kind === "kubernetes_workload") {
        return "Kubernetes workload"
    }

    if (kind === "helm_release") {
        return "Helm release"
    }

    if (kind === "portainer_stack") {
        return "Portainer stack"
    }

    if (kind === "docker_compose") {
        return deploymentEnvironmentType === "podman" ? "Podman Compose project" : "Docker Compose project"
    }

    return t("executors.target.kind.container")
}

export function buildExecutorTargetDisplay(
    deploymentEnvironmentType: DeploymentEnvironmentType,
    targetRef: ExecutorTargetRef,
    t: TFunction,
): ExecutorTargetDisplay {
    if (targetRef.mode === "ssh_compose") {
        return {
            kind: "ssh_compose",
            title: targetRef.project,
            subtitle: targetRef.working_dir,
            summary: `${targetRef.project} / ${targetRef.working_dir}`,
            badges: ["SSH Compose", targetRef.tool],
            details: [{label: t("sshExecutor.strategy"), value: t(`sshExecutor.${targetRef.write_strategy}`)}],
            groupedServices: getGroupedBindingServiceOptions(targetRef),
        }
    }
    if (isKubernetesTarget(deploymentEnvironmentType)) {
        const namespace = stringifyTargetValue(targetRef.namespace)
        if (isHelmReleaseTarget(targetRef)) {
            const releaseName = stringifyTargetValue(targetRef.release_name)
            const chartName = stringifyTargetValue(targetRef.chart_name)
            const chartVersion = stringifyTargetValue(targetRef.chart_version)
            const appVersion = stringifyTargetValue(targetRef.app_version)
            const workloads = Array.isArray(targetRef.workloads)
                ? targetRef.workloads
                    .map((workload) => {
                        const workloadKind = stringifyTargetValue(workload.kind)
                        const workloadName = stringifyTargetValue(workload.name)
                        return [workloadKind, workloadName].filter(Boolean).join("/")
                    })
                    .filter(Boolean)
                : []
            const workloadCount = Number.isInteger(targetRef.service_count) ? String(targetRef.service_count) : (workloads.length > 0 ? String(workloads.length) : "")
            const cardDetails = [
                { label: t("executors.target.details.namespace"), value: namespace || "-" },
                { label: t("executors.target.details.releaseName"), value: releaseName || "-" },
                { label: t("executors.target.details.chartName"), value: chartName || "-" },
                { label: t("executors.target.details.chartVersion"), value: chartVersion || "-" },
                { label: t("executors.target.details.appVersion"), value: appVersion || "-" },
            ]

            return {
                kind: "helm_release",
                title: releaseName || "-",
                subtitle: namespace || null,
                summary: [namespace, releaseName, chartName].filter(Boolean).join(" / ") || "-",
                badges: [deploymentEnvironmentType, getTargetKindLabel("helm_release", t, deploymentEnvironmentType)],
                cardDetails,
                details: [
                    ...cardDetails,
                    { label: t("executors.target.details.workloads"), value: workloads.join(", ") || "-" },
                    { label: t("executors.target.details.workloadCount"), value: workloadCount || "-" },
                ],
            }
        }
        const kind = stringifyTargetValue(targetRef.kind)
        const name = stringifyTargetValue(targetRef.name)
        if (isKubernetesWorkloadTarget(targetRef)) {
            const services = getGroupedBindingServiceOptions(targetRef)
            const serviceCount = Number.isInteger(targetRef.service_count) ? String(targetRef.service_count) : (services.length > 0 ? String(services.length) : "")
            const serviceCountSummary = serviceCount ? t("executors.target.serviceCountSummary", { count: Number(serviceCount) }) : ""
            const serviceList = services.map((item) => item.service).join(", ")
            const summary = [namespace, kind, name, serviceCountSummary].filter(Boolean).join(" / ") || "-"
            const subtitle = [namespace, kind].filter(Boolean).join(" · ") || null

            return {
                kind: "kubernetes_workload",
                title: name || "-",
                subtitle,
                summary,
                badges: [deploymentEnvironmentType, getTargetKindLabel("kubernetes_workload", t, deploymentEnvironmentType)],
                groupedServices: services,
                details: [
                    { label: t("executors.target.details.namespace"), value: namespace || "-" },
                    { label: t("executors.target.details.kind"), value: kind || "-" },
                    { label: t("executors.target.details.workload"), value: name || "-" },
                    { label: t("executors.target.details.services"), value: serviceList || "-" },
                    { label: t("executors.target.details.serviceCount"), value: serviceCount || "-" },
                ],
            }
        }
        const container = stringifyTargetValue(targetRef.container)
        const summary = [namespace, kind, name, container].filter(Boolean).join(" / ") || "-"
        const subtitle = [namespace, kind].filter(Boolean).join(" · ") || null

        return {
            kind: "kubernetes",
            title: name || container || "-",
            subtitle,
            summary,
            badges: [deploymentEnvironmentType, getTargetKindLabel("kubernetes", t, deploymentEnvironmentType)],
            details: [
                { label: t("executors.target.details.namespace"), value: namespace || "-" },
                { label: t("executors.target.details.kind"), value: kind || "-" },
                { label: t("executors.target.details.workload"), value: name || "-" },
                { label: t("executors.target.details.container"), value: container || "-" },
            ],
        }
    }

    if (deploymentEnvironmentType === "portainer" || isPortainerStackTarget(targetRef)) {
        const endpointId = Number.isInteger(targetRef.endpoint_id) ? String(targetRef.endpoint_id) : ""
        const stackId = Number.isInteger(targetRef.stack_id) ? String(targetRef.stack_id) : ""
        const stackName = stringifyTargetValue(targetRef.stack_name)
        const stackType = stringifyTargetValue(targetRef.stack_type)
        const entrypoint = stringifyTargetValue(targetRef.entrypoint)
        const projectPath = stringifyTargetValue(targetRef.project_path)
        const services = getPortainerStackServiceOptions(targetRef)
        const serviceCount = Number.isInteger(targetRef.service_count) ? String(targetRef.service_count) : (services.length > 0 ? String(services.length) : "")
        const serviceList = services.map((item) => item.service).join(", ")
        const identity = [stackName, stackId ? `#${stackId}` : ""].filter(Boolean).join(" ") || "-"
        const subtitle = [endpointId ? `endpoint:${endpointId}` : "", stackType].filter(Boolean).join(" · ") || null

        return {
            kind: "portainer_stack",
            title: stackName || "-",
            subtitle,
            summary: identity,
            badges: [deploymentEnvironmentType, getTargetKindLabel("portainer_stack", t, deploymentEnvironmentType)],
            groupedServices: services,
            details: [
                { label: t("executors.target.details.endpointId"), value: endpointId || "-" },
                { label: t("executors.target.details.stackId"), value: stackId || "-" },
                { label: t("executors.target.details.stackName"), value: stackName || "-" },
                { label: t("executors.target.details.stackType"), value: stackType || "-" },
                { label: t("executors.target.details.services"), value: serviceList || "-" },
                { label: t("executors.target.details.serviceCount"), value: serviceCount || "-" },
                { label: t("executors.target.details.entrypoint"), value: entrypoint || "-" },
                { label: t("executors.target.details.projectPath"), value: projectPath || "-" },
            ],
        }
    }

    if (isDockerComposeTarget(targetRef)) {
        const project = stringifyTargetValue(targetRef.project)
        const workingDir = stringifyTargetValue(targetRef.working_dir)
        const configFiles = Array.isArray(targetRef.config_files) ? targetRef.config_files.filter((item): item is string => typeof item === "string" && item.trim().length > 0) : []
        const services = getGroupedBindingServiceOptions(targetRef)
        const serviceCount = Number.isInteger(targetRef.service_count) ? String(targetRef.service_count) : (services.length > 0 ? String(services.length) : "")
        const serviceCountSummary = serviceCount ? t("executors.target.serviceCountSummary", { count: Number(serviceCount) }) : ""
        const serviceList = services.map((item) => item.service).join(", ")

        return {
            kind: "docker_compose",
            title: project || "-",
            subtitle: workingDir || null,
            summary: [project, serviceCountSummary].filter(Boolean).join(" · ") || "-",
            badges: [deploymentEnvironmentType, getTargetKindLabel("docker_compose", t, deploymentEnvironmentType)],
            groupedServices: services,
            details: [
                { label: t("executors.target.details.project"), value: project || "-" },
                { label: t("executors.target.details.workingDir"), value: workingDir || "-" },
                { label: t("executors.target.details.configFiles"), value: configFiles.join(", ") || "-" },
                { label: t("executors.target.details.services"), value: serviceList || "-" },
                { label: t("executors.target.details.serviceCount"), value: serviceCount || "-" },
            ],
        }
    }

    const containerTargetRef = targetRef as ContainerExecutorTargetRef
    const containerName = stringifyTargetValue(containerTargetRef.container_name)
    const containerId = stringifyTargetValue(containerTargetRef.container_id)
    const displayContainerId = containerId ? shortenContainerId(containerId) : ""

    return {
        kind: "container",
        title: containerName || displayContainerId || "-",
        subtitle: containerName && displayContainerId ? displayContainerId : null,
        summary: [containerName, displayContainerId].filter(Boolean).join(" / ") || "-",
        badges: [deploymentEnvironmentType, getTargetKindLabel("container", t, deploymentEnvironmentType)],
        details: [
            { label: t("executors.target.details.container"), value: containerName || "-" },
            { label: t("executors.target.details.containerId"), value: displayContainerId || "-" },
        ],
    }
}

export function groupExecutorDiscoveryTargets(items: RuntimeTargetDiscoveryItem[]): ExecutorDiscoveryTargetGroup[] {
    return items.map((item) => ({
        kind: "single_target",
        key: `${item.deployment_environment_type}-${item.name}-${JSON.stringify(item.target_ref)}`,
        target: item,
    }))
}

interface BuildExecutorPayloadParams {
    values: ExecutorFormValues
    effectiveTrackerSourceId: string
    selectedTargetRef: ExecutorTargetRef
    trackers?: TrackerStatus[]
    serviceBindings?: ExecutorServiceBindingFormValue[]
    existingHealthCheck?: HealthCheckProfile | null
}

function readinessInputs(health?: HealthCheckProfile | null) {
    return Object.fromEntries(READINESS_FIELDS.map(({ key, defaultValue }) => [
        `health_check_${key}`, String(health?.[key] ?? defaultValue),
    ]))
}
export function createDefaultExecutorValues(defaultDeploymentEnvironment?: DeploymentEnvironment): ExecutorFormValues {
    const defaultDeploymentEnvironmentType =
        defaultDeploymentEnvironment?.type === "docker"
        || defaultDeploymentEnvironment?.type === "podman"
        || defaultDeploymentEnvironment?.type === "kubernetes"
        || defaultDeploymentEnvironment?.type === "portainer"
        || defaultDeploymentEnvironment?.type === "ssh"
            ? defaultDeploymentEnvironment.type
            : "docker"

    return {
        name: "",
        deployment_environment_type: defaultDeploymentEnvironmentType,
        deployment_environment_id: defaultDeploymentEnvironment ? String(defaultDeploymentEnvironment.id) : "",
        tracker_name: "",
        tracker_source_id: "",
        channel_name: "",
        enabled: true,
        update_mode: "manual",
        auto_update_policy: "all",
        image_selection_mode: "replace_tag_on_current_image",
        image_reference_mode: "digest",
        allow_never_pull_override: false,
        description: "",
        maintenance_timezone: "UTC",
        maintenance_days: [],
        maintenance_start_time: "02:00",
        maintenance_end_time: "05:00",
        health_check_notify_result: false,
        health_check_readiness_enabled: true,
        health_check_use_system_readiness_defaults: true,
        ...readinessInputs(),
        health_check_strategy: "none",
        health_check_failure_policy: "mark_failed",
        health_check_grace_period_seconds: "15",
        health_check_attempt_timeout_seconds: "10",
        health_check_interval_seconds: "5",
        health_check_probe_window_seconds: "180",
        health_check_http_host: "",
        health_check_http_path: "/health",
        health_check_http_port: "",
        health_check_http_scheme: "http",
        health_check_http_method: "GET",
        health_check_http_expected_status_codes: "",
        health_check_tcp_host: "",
        health_check_tcp_port: "",
    }
}

export function buildExecutorFormValues(config: ExecutorConfig): ExecutorFormValues {
    const health = config.health_check ?? null
    const storedStrategy = health?.strategy ?? "none"
    const supplementalStrategy = storedStrategy === "manual_http" || storedStrategy === "manual_tcp"
        ? storedStrategy
        : "none"
    const readinessEnabled = health?.readiness_enabled
        ?? (health ? storedStrategy !== "none" || health.use_default_strategy : true)
    return {
        name: config.name,
        deployment_environment_type: config.deployment_environment_type,
        deployment_environment_id: String(config.deployment_environment_id),
        tracker_name: config.tracker_name,
        tracker_source_id: config.tracker_source_id ? String(config.tracker_source_id) : "",
        channel_name: config.channel_name ?? "",
        enabled: config.enabled,
        update_mode: config.update_mode,
        auto_update_policy: config.auto_update_policy ?? "all",
        image_selection_mode: config.image_selection_mode ?? "replace_tag_on_current_image",
        image_reference_mode: config.image_reference_mode ?? "digest",
        allow_never_pull_override: config.target_ref?.mode === "kubernetes_workload" && config.target_ref.allow_never_pull_override === true,
        description: config.description ?? "",
        maintenance_timezone: config.maintenance_window?.timezone ?? "UTC",
        maintenance_days: (config.maintenance_window?.days_of_week ?? []).map((day) => String(day)),
        maintenance_start_time: config.maintenance_window?.start_time ?? "02:00",
        maintenance_end_time: config.maintenance_window?.end_time ?? "05:00",
        health_check_notify_result: health?.notify_result ?? false,
        health_check_readiness_enabled: readinessEnabled,
        health_check_use_system_readiness_defaults: health?.use_system_readiness_defaults ?? true,
        ...readinessInputs(health),
        health_check_strategy: supplementalStrategy,
        health_check_failure_policy: normalizeHealthCheckFailurePolicy(health?.failure_policy),
        health_check_grace_period_seconds: String(health?.grace_period_seconds ?? 0),
        health_check_attempt_timeout_seconds: String(health?.attempt_timeout_seconds ?? 0),
        health_check_interval_seconds: String(health?.interval_seconds ?? 0),
        health_check_probe_window_seconds: String(health?.probe_window_seconds ?? 0),
        health_check_http_host: health?.http?.host ?? "",
        health_check_http_path: health?.http?.path ?? "/health",
        health_check_http_port: health?.http?.port == null ? "" : String(health.http.port),
        health_check_http_scheme: health?.http?.scheme ?? "http",
        health_check_http_method: health?.http?.method ?? "GET",
        health_check_http_expected_status_codes: formatStatusCodes(health?.http?.expected_status_codes),
        health_check_tcp_host: health?.tcp?.host ?? "",
        health_check_tcp_port: health?.tcp?.port == null ? "" : String(health.tcp.port),
    }
}

export function buildExecutorReviewItems({
    values,
    t,
    selectedDeploymentEnvironment,
    selectedBindableSource,
    selectedTargetRef,
    serviceBindings = [],
}: BuildExecutorReviewItemsParams): ExecutorReviewItem[] {
    const targetDisplay = buildExecutorTargetDisplay(values.deployment_environment_type, selectedTargetRef, t)
    const updateModeValue = values.update_mode === "maintenance_window"
        ? `${t(`executors.modes.${values.update_mode}`)} ${values.maintenance_start_time} - ${values.maintenance_end_time}`
        : t(`executors.modes.${values.update_mode}`)

    if (usesGroupedServiceBindings(selectedTargetRef)) {
        return [
            { label: t("executors.review.name"), value: values.name || "-" },
            {
                label: t("executors.review.deploymentEnvironment"),
                value: selectedDeploymentEnvironment ? `${selectedDeploymentEnvironment.name} (${selectedDeploymentEnvironment.type})` : "-",
            },
            { label: t("executors.review.targetType"), value: getTargetKindLabel(targetDisplay.kind, t) },
            { label: t("executors.review.target"), value: formatTargetRef(values.deployment_environment_type, selectedTargetRef) },
            {
                label: t("executors.review.serviceBindings"),
                value: serviceBindings.length > 0
                    ? serviceBindings.map((binding) => `${binding.service} → ${binding.tracker_name || "-"} / ${binding.channel_name || "-"}`).join("; ")
                    : "-",
            },
            { label: t("executors.review.mode"), value: updateModeValue },
            { label: t("executors.review.imageStrategy"), value: t(`executors.imageStrategy.${values.image_selection_mode}`) },
            { label: t("executors.review.imageReference"), value: t(`executors.imageReferenceStrategy.${values.image_reference_mode}`) },
            { label: t("executors.review.status"), value: values.enabled ? t("common.enabled") : t("common.disabled") },
        ]
    }

    const reviewItems = [
        { label: t("executors.review.name"), value: values.name || "-" },
        {
            label: t("executors.review.deploymentEnvironment"),
            value: selectedDeploymentEnvironment ? `${selectedDeploymentEnvironment.name} (${selectedDeploymentEnvironment.type})` : "-",
        },
        { label: t("executors.review.tracker"), value: values.tracker_name || "-" },
        { label: t("executors.review.source"), value: selectedBindableSource?.source_key || "-" },
        { label: t("executors.review.targetType"), value: getTargetKindLabel(targetDisplay.kind, t) },
        { label: t("executors.review.target"), value: formatTargetRef(values.deployment_environment_type, selectedTargetRef) },
        { label: t("executors.review.mode"), value: updateModeValue },
    ]

    if (!isHelmReleaseTarget(selectedTargetRef)) {
        reviewItems.push(
            { label: t("executors.review.imageStrategy"), value: t(`executors.imageStrategy.${values.image_selection_mode}`) },
            { label: t("executors.review.imageReference"), value: t(`executors.imageReferenceStrategy.${values.image_reference_mode}`) },
        )
    }

    reviewItems.push({ label: t("executors.review.status"), value: values.enabled ? t("common.enabled") : t("common.disabled") })
    return reviewItems
}

export function getExecutorTargetValidationMessage({
    values,
    t,
    selectedDeploymentEnvironment,
    selectedTargetRef,
}: GetExecutorTargetValidationMessageParams): string | null {
    if (!values.name.trim()) {
        return t("executors.validation.nameRequired")
    }

    if (!selectedDeploymentEnvironment) {
        return t("executors.validation.deploymentEnvironmentRequired")
    }

    if (selectedDeploymentEnvironment.type !== values.deployment_environment_type) {
        return t("executors.validation.deploymentEnvironmentMismatch")
    }

    if (values.deployment_environment_type === "ssh") {
        return selectedTargetRef.mode === "ssh_compose" && selectedTargetRef.project && selectedTargetRef.working_dir && Array.isArray(selectedTargetRef.services) && selectedTargetRef.services.length
            ? null : t("sshExecutor.analyzeFirst")
    }

    if (values.deployment_environment_type === "kubernetes") {
        if (isHelmReleaseTarget(selectedTargetRef)) {
            const hasHelmRelease = [selectedTargetRef.namespace, selectedTargetRef.release_name].every(
                (value) => typeof value === "string" && value.trim().length > 0,
            )
            return hasHelmRelease ? null : t("executors.validation.helmReleaseTargetRequired")
        }
        if (!isKubernetesWorkloadTarget(selectedTargetRef)) {
            return t("executors.validation.kubernetesSingleContainer")
        }
        const hasWorkload = [selectedTargetRef.namespace, selectedTargetRef.kind, selectedTargetRef.name].every(
            (value) => typeof value === "string" && value.trim().length > 0,
        )
        if (!hasWorkload) {
            return t("executors.validation.kubernetesSingleContainer")
        }
        return null
    }

    if (values.deployment_environment_type === "portainer") {
        if (!isPortainerStackTarget(selectedTargetRef)) {
            return t("executors.validation.portainerStackTargetRequired")
        }

        const hasRequiredIdentity = Number.isInteger(selectedTargetRef.endpoint_id)
            && Number.isInteger(selectedTargetRef.stack_id)
            && typeof selectedTargetRef.stack_name === "string"
            && selectedTargetRef.stack_name.trim().length > 0
            && typeof selectedTargetRef.stack_type === "string"
            && selectedTargetRef.stack_type.trim().length > 0
        if (!hasRequiredIdentity) {
            return t("executors.validation.portainerStackTargetIncomplete")
        }
    }

    if ((values.deployment_environment_type === "docker" || values.deployment_environment_type === "podman") && !hasContainerRuntimeTarget(selectedTargetRef)) {
        return t("executors.validation.containerTargetRequired")
    }

    return null
}

export function getExecutorBindingValidationMessage({
    values,
    t,
    selectedDeploymentEnvironment,
    isContainerRuntime,
    selectedTracker,
    selectedTrackerBindableSources,
    trackerSourceId,
    selectedBindableSource,
}: GetExecutorBindingValidationMessageParams): string | null {
    if (!selectedDeploymentEnvironment) {
        return t("executors.validation.deploymentEnvironmentRequired")
    }

    if (!values.tracker_name) {
        return t("executors.validation.trackerRequired")
    }

    if (isContainerRuntime) {
        if (trackerSourceId && !selectedBindableSource) {
            return t("executors.validation.trackerSourceMissing")
        }

        if (selectedBindableSource && !selectedBindableSource.enabled) {
            return t("executors.validation.trackerSourceUnavailable")
        }

        if (!selectedTracker || selectedTrackerBindableSources.length === 0) {
            return t("executors.validation.trackerImageStrategyIncompatible")
        }

        if (selectedTrackerBindableSources.length > 1 && !trackerSourceId) {
            return t("executors.validation.trackerSourceRequired")
        }
    }

    if (!values.channel_name) {
        return t("executors.validation.channelRequired")
    }

    if (selectedBindableSource) {
        const matchingChannel = (selectedBindableSource.release_channels ?? []).find((channel) => channel.name === values.channel_name) ?? null
        if (matchingChannel === null) {
            return t("executors.validation.channelMissing")
        }
        if (matchingChannel.enabled === false) {
            return t("executors.validation.channelUnavailable")
        }
    }

    return null
}

export function getExecutorServiceBindingValidationMessage({
    bindings,
    trackers,
    t,
}: GetExecutorServiceBindingValidationMessageParams): string | null {
    if (bindings.length === 0) {
        return t("executors.validation.serviceBindingRequired")
    }

    const seenServices = new Set<string>()

    for (const binding of bindings) {
        if (!binding.service.trim()) {
            return t("executors.validation.serviceSelectionRequired")
        }

        const normalizedService = normalizeExecutorServiceKey(binding.service)
        if (seenServices.has(normalizedService)) {
            return t("executors.validation.duplicateServiceBinding")
        }
        seenServices.add(normalizedService)

        if (!binding.tracker_name) {
            return t("executors.validation.trackerRequired")
        }

        const {
            selectedTracker,
            selectedTrackerBindableSources,
            effectiveTrackerSourceId,
            selectedBindableSource,
        } = resolveExecutorServiceBinding(binding, trackers)

        if (effectiveTrackerSourceId && !selectedBindableSource) {
            return t("executors.validation.trackerSourceMissing")
        }

        if (selectedBindableSource && !selectedBindableSource.enabled) {
            return t("executors.validation.trackerSourceUnavailable")
        }

        if (!selectedTracker || selectedTrackerBindableSources.length === 0) {
            return t("executors.validation.trackerImageStrategyIncompatible")
        }

        if (selectedTrackerBindableSources.length > 1 && !effectiveTrackerSourceId) {
            return t("executors.validation.trackerSourceRequired")
        }

        if (!binding.channel_name) {
            return t("executors.validation.channelRequired")
        }

        if (selectedBindableSource) {
            const matchingChannel = (selectedBindableSource.release_channels ?? []).find((channel) => channel.name === binding.channel_name) ?? null
            if (matchingChannel === null) {
                return t("executors.validation.channelMissing")
            }
            if (matchingChannel.enabled === false) {
                return t("executors.validation.channelUnavailable")
            }
        }
    }

    return null
}

export function getExecutorValidationMessage({
    values,
    t,
    selectedDeploymentEnvironment,
    isContainerRuntime,
    selectedTracker,
    selectedTrackerBindableSources,
    trackerSourceId,
    selectedBindableSource,
    selectedTargetRef,
}: GetExecutorValidationMessageParams): string | null {
    const targetValidationMessage = getExecutorTargetValidationMessage({
        values,
        t,
        selectedDeploymentEnvironment,
        selectedTargetRef,
    })
    if (targetValidationMessage) {
        return targetValidationMessage
    }

    const bindingValidationMessage = getExecutorBindingValidationMessage({
        values,
        t,
        selectedDeploymentEnvironment,
        isContainerRuntime,
        selectedTracker,
        selectedTrackerBindableSources,
        trackerSourceId,
        selectedBindableSource,
    })
    if (bindingValidationMessage) {
        return bindingValidationMessage
    }

    if (!isHelmReleaseTarget(selectedTargetRef) && values.image_selection_mode === "use_tracker_image_and_tag" && !selectedBindableSource?.source_config?.image) {
        return t("executors.validation.trackerImageStrategyIncompatible")
    }

    if (values.update_mode === "maintenance_window") {
        if (!values.maintenance_start_time || !values.maintenance_end_time) {
            return t("executors.validation.maintenanceTimeRequired")
        }
    }

    const healthCheckValidationMessage = getHealthCheckValidationMessage(values, t)
    if (healthCheckValidationMessage) {
        return healthCheckValidationMessage
    }

    return null
}

function getHealthCheckValidationMessage(values: ExecutorFormValues, t: TFunction): string | null {
    if (!(values.health_check_readiness_enabled ?? true)) {
        return null
    }
    for (const field of READINESS_FIELDS) {
        const raw = values[`health_check_${field.key}`] ?? String(field.defaultValue)
        if (!/^\d+$/.test(raw) || Number(raw) < field.min || Number(raw) > field.max) return t("readiness.invalid")
    }
    if (values.deployment_environment_type === "ssh" || values.health_check_strategy === "none") {
        return null
    }

    if (toNonNegativeInt(values.health_check_attempt_timeout_seconds) <= 0
        || toNonNegativeInt(values.health_check_interval_seconds) <= 0
        || toNonNegativeInt(values.health_check_probe_window_seconds) <= 0) {
        return t("executors.validation.healthCheckTimingRequired")
    }

    if (toNonNegativeInt(values.health_check_probe_window_seconds) < toNonNegativeInt(values.health_check_attempt_timeout_seconds)) {
        return t("executors.validation.healthCheckWindowTooSmall")
    }

    if (values.health_check_strategy === "manual_http") {
        if (!values.health_check_http_host.trim()) {
            return t("executors.validation.healthCheckHostRequired")
        }
        if (!isValidProbeHost(values.health_check_http_host)) {
            return t("executors.validation.healthCheckHostInvalid")
        }
        if (!values.health_check_http_path.trim()) {
            return t("executors.validation.healthCheckHttpPathRequired")
        }
        if (!values.health_check_http_path.trim().startsWith("/")) {
            return t("executors.validation.healthCheckHttpPathInvalid")
        }
        if (!values.health_check_http_port.trim()) {
            return t("executors.validation.healthCheckTcpPortRequired")
        }
        if (!isRequiredPortValue(values.health_check_http_port)) {
            return t("executors.validation.healthCheckPortInvalid")
        }
        if (!areStatusCodesValid(values.health_check_http_expected_status_codes)) {
            return t("executors.validation.healthCheckStatusCodesInvalid")
        }
    }

    if (values.health_check_strategy === "manual_tcp") {
        if (!values.health_check_tcp_host.trim()) {
            return t("executors.validation.healthCheckHostRequired")
        }
        if (!isValidProbeHost(values.health_check_tcp_host)) {
            return t("executors.validation.healthCheckHostInvalid")
        }
        if (!values.health_check_tcp_port.trim()) {
            return t("executors.validation.healthCheckTcpPortRequired")
        }
        if (!isRequiredPortValue(values.health_check_tcp_port)) {
            return t("executors.validation.healthCheckPortInvalid")
        }
    }

    return null
}

export function buildExecutorPayload({
    values,
    effectiveTrackerSourceId,
    selectedTargetRef,
    trackers = [],
    serviceBindings = [],
    existingHealthCheck = null,
}: BuildExecutorPayloadParams): ExecutorConfig {
    const targetRef = { ...selectedTargetRef }
    delete targetRef.allow_never_pull_override
    if (targetRef.mode === "kubernetes_workload" && values.allow_never_pull_override) {
        targetRef.allow_never_pull_override = true
    }
    if (targetRef.mode === "ssh_compose") {
        delete targetRef.services
        delete targetRef.service_count
    }
    const resolvedComposeBindings = usesGroupedServiceBindings(selectedTargetRef)
        ? buildExecutorServiceBindingsPayload(serviceBindings, trackers)
        : []

    return {
        name: values.name,
        deployment_environment_type: values.deployment_environment_type,
        deployment_environment_id: Number(values.deployment_environment_id),
        tracker_name: usesGroupedServiceBindings(selectedTargetRef) ? (serviceBindings[0]?.tracker_name ?? "") : values.tracker_name,
        tracker_source_id: usesGroupedServiceBindings(selectedTargetRef)
            ? (resolvedComposeBindings[0]?.tracker_source_id ?? null)
            : (effectiveTrackerSourceId ? Number(effectiveTrackerSourceId) : null),
        channel_name: usesGroupedServiceBindings(selectedTargetRef) ? (serviceBindings[0]?.channel_name || null) : (values.channel_name || null),
        enabled: values.enabled,
        update_mode: values.update_mode,
        auto_update_policy: values.auto_update_policy ?? "all",
        image_selection_mode: values.image_selection_mode,
        image_reference_mode: values.image_reference_mode,
        target_ref: targetRef,
        service_bindings: resolvedComposeBindings,
        maintenance_window: values.update_mode === "maintenance_window"
            ? {
                timezone: values.maintenance_timezone,
                days_of_week: values.maintenance_days.map((day) => Number(day)).sort((left, right) => left - right),
                start_time: values.maintenance_start_time,
                end_time: values.maintenance_end_time,
            }
            : null,
        description: values.description || null,
        health_check: buildHealthCheckPayload(values, existingHealthCheck),
    }
}

function normalizeHealthCheckFailurePolicy(value: unknown): HealthCheckFailurePolicy {
    return value === "mark_degraded" ? "mark_degraded" : "mark_failed"
}

function buildHealthCheckPayload(values: ExecutorFormValues, existingHealthCheck: HealthCheckProfile | null): HealthCheckProfile {
    const readinessEnabled = values.health_check_readiness_enabled ?? true
    const strategy = readinessEnabled
        && values.deployment_environment_type !== "ssh"
        && (values.health_check_strategy === "manual_http" || values.health_check_strategy === "manual_tcp")
        ? values.health_check_strategy
        : "none"
    return {
        strategy,
        notify_result: readinessEnabled && (values.health_check_notify_result ?? false),
        readiness_enabled: readinessEnabled,
        use_system_readiness_defaults: values.health_check_use_system_readiness_defaults ?? true,
        ...Object.fromEntries(READINESS_FIELDS.map(({ key, defaultValue }) => [
            key, Number(values[`health_check_${key}`] ?? defaultValue),
        ])),
        use_default_strategy: false,
        failure_policy: strategy === "none" ? "mark_failed" : normalizeHealthCheckFailurePolicy(values.health_check_failure_policy),
        grace_period_seconds: toNonNegativeInt(values.health_check_grace_period_seconds),
        attempt_timeout_seconds: toNonNegativeInt(values.health_check_attempt_timeout_seconds),
        interval_seconds: toNonNegativeInt(values.health_check_interval_seconds),
        probe_window_seconds: toNonNegativeInt(values.health_check_probe_window_seconds),
        services: strategy === "none" ? null : (existingHealthCheck?.services ?? null),
        http: strategy === "manual_http" ? buildHttpHealthCheckPayload(values, existingHealthCheck?.http ?? null) : null,
        tcp: strategy === "manual_tcp" ? { host: values.health_check_tcp_host.trim(), port: toNonNegativeInt(values.health_check_tcp_port) } : null,
    }
}

function buildHttpHealthCheckPayload(
    values: ExecutorFormValues,
    existingHttp: HealthCheckHttpConfig | null,
): HealthCheckHttpConfig {
    const statusCodes = parseStatusCodes(values.health_check_http_expected_status_codes)

    return {
        path: values.health_check_http_path.trim() || "/",
        host: values.health_check_http_host.trim(),
        port: parseOptionalPort(values.health_check_http_port),
        scheme: values.health_check_http_scheme,
        method: values.health_check_http_method,
        expected_status_codes: statusCodes.length > 0 ? statusCodes : null,
        expected_body_regex: existingHttp?.expected_body_regex ?? null,
        headers: existingHttp?.headers ?? {},
        tls_skip_verify: existingHttp?.tls_skip_verify ?? false,
    }
}

function toNonNegativeInt(value: string): number {
    const parsed = Number.parseInt(value, 10)
    return Number.isFinite(parsed) && parsed >= 0 ? parsed : 0
}

function parseOptionalPort(value: string): number | null {
    if (!value.trim()) {
        return null
    }

    const parsed = toNonNegativeInt(value)
    return parsed > 0 ? parsed : null
}

function parseStatusCodes(value: string): number[] {
    if (!areStatusCodesValid(value)) {
        return []
    }

    return value
        .split(",")
        .map((entry) => Number.parseInt(entry.trim(), 10))
        .filter((entry) => Number.isInteger(entry))
}

function areStatusCodesValid(value: string): boolean {
    if (!value.trim()) {
        return true
    }

    return value.split(",").every((entry) => {
        const trimmed = entry.trim()
        const parsed = Number.parseInt(trimmed, 10)
        return /^\d{3}$/.test(trimmed) && parsed >= 100 && parsed <= 599
    })
}

function isValidProbeHost(value: string): boolean {
    const normalized = value.trim()
    return normalized.length > 0
        && normalized.length <= 253
        && !normalized.includes("://")
        && !normalized.includes("/")
}

function isRequiredPortValue(value: string): boolean {
    const parsed = Number.parseInt(value, 10)
    return /^\d+$/.test(value.trim()) && parsed >= 1 && parsed <= 65535
}

function formatStatusCodes(value?: number[] | null): string {
    return value?.join(",") ?? ""
}

function formatApiErrorDetail(detail: unknown): string | null {
    if (typeof detail === "string") {
        return detail.trim() || null
    }

    if (Array.isArray(detail)) {
        const messages = detail.map((entry) => {
            if (typeof entry === "string") {
                return entry
            }

            if (entry && typeof entry === "object") {
                const message = (entry as { msg?: unknown }).msg
                if (typeof message === "string" && message.trim()) {
                    return message
                }

                try {
                    return JSON.stringify(entry)
                } catch {
                    return String(entry)
                }
            }

            return String(entry)
        }).filter((message) => message.trim().length > 0)

        return messages.length > 0 ? messages.join("; ") : null
    }

    if (detail && typeof detail === "object") {
        const message = (detail as { msg?: unknown }).msg
        if (typeof message === "string" && message.trim()) {
            return message
        }

        try {
            return JSON.stringify(detail)
        } catch {
            return String(detail)
        }
    }

    if (detail == null) {
        return null
    }

    return String(detail)
}

export function getApiErrorDetailMessage(error: unknown): string | null {
    const detail = (error as { response?: { data?: { detail?: unknown } } })?.response?.data?.detail
    return formatApiErrorDetail(detail)
}

export function formatTargetRef(deploymentEnvironmentType: DeploymentEnvironmentType, targetRef: ExecutorTargetRef): string {
    if (targetRef.mode === "ssh_compose") return [targetRef.project, targetRef.working_dir].filter(Boolean).join(" / ") || "-"
    if (deploymentEnvironmentType === "kubernetes") {
        if (isHelmReleaseTarget(targetRef)) {
            return [targetRef.namespace, targetRef.release_name, targetRef.chart_name]
                .filter((value): value is string => typeof value === "string" && value.trim().length > 0)
                .join(" / ") || "-"
        }
        if (isKubernetesWorkloadTarget(targetRef)) {
            return [targetRef.namespace, targetRef.kind, targetRef.name]
                .filter((value): value is string => typeof value === "string" && value.trim().length > 0)
                .join(" / ") || "-"
        }
        return [targetRef.namespace, targetRef.kind, targetRef.name, targetRef.container]
            .filter((value): value is string => typeof value === "string" && value.trim().length > 0)
            .join(" / ") || "-"
    }

    if (deploymentEnvironmentType === "portainer" || isPortainerStackTarget(targetRef)) {
        const stackName = typeof targetRef.stack_name === "string" ? targetRef.stack_name.trim() : ""
        const stackId = Number.isInteger(targetRef.stack_id) ? String(targetRef.stack_id) : ""
        const endpointId = Number.isInteger(targetRef.endpoint_id) ? String(targetRef.endpoint_id) : ""
        const identity = [stackName, stackId ? `#${stackId}` : ""].filter(Boolean).join(" ")
        const endpoint = endpointId ? `endpoint:${endpointId}` : ""
        return [identity, endpoint].filter(Boolean).join(" / ") || "-"
    }

    if (isDockerComposeTarget(targetRef)) {
        return [targetRef.project, targetRef.working_dir]
            .filter((value): value is string => typeof value === "string" && value.trim().length > 0)
            .join(" / ") || "-"
    }

    return [targetRef.container_name, targetRef.container_id]
        .filter((value): value is string => typeof value === "string" && value.trim().length > 0)
        .join(" / ") || "-"
}

export function hasContainerRuntimeTarget(targetRef: ExecutorTargetRef): boolean {
    if (isKubernetesWorkloadTarget(targetRef)) {
        return [targetRef.namespace, targetRef.kind, targetRef.name].every(
            (value) => typeof value === "string" && value.trim().length > 0,
        )
    }

    if (isDockerComposeTarget(targetRef)) {
        const hasProject = typeof targetRef.project === "string" && targetRef.project.trim().length > 0
        return hasProject
    }

    if (targetRef.mode === "portainer_stack") {
        const hasEndpointId = Number.isInteger(targetRef.endpoint_id)
        const hasStackId = Number.isInteger(targetRef.stack_id)
        const hasStackName = typeof targetRef.stack_name === "string" && targetRef.stack_name.trim().length > 0
        const hasStackType = typeof targetRef.stack_type === "string" && targetRef.stack_type.trim().length > 0
        return hasEndpointId && hasStackId && hasStackName && hasStackType
    }

    if (isHelmReleaseTarget(targetRef)) {
        return [targetRef.namespace, targetRef.release_name].every(
            (value) => typeof value === "string" && value.trim().length > 0,
        )
    }

    return [targetRef.container_name, targetRef.container_id].some(
        (value) => typeof value === "string" && value.trim().length > 0,
    )
}
