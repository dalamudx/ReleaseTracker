import type {
    CreateDeploymentEnvironmentRequest,
    DeploymentEnvironment,
    DeploymentEnvironmentType,
    UpdateDeploymentEnvironmentRequest,
} from "@/api/types"

export type ConnectionSummary = {
    primary: string
    secondary?: string
}

export type DeploymentEnvironmentFormValues = {
    name: string
    type: DeploymentEnvironmentType
    enabled: boolean
    description: string
    credential_id: string
    socket: string
    tls_verify: boolean
    api_version: string
    context: string
    namespaces: string[]
    in_cluster: boolean
    base_url: string
    endpoint_id: string
    endpoint_name: string
    ssh_host?: string
    ssh_port?: string
    ssh_username?: string
    ssh_host_key?: string
    ssh_proxy_id?: string
    ssh_allow_proxy?: boolean
}

export function buildConnectionSummary(deploymentEnvironment: DeploymentEnvironment): ConnectionSummary {
    const config = deploymentEnvironment.config ?? {}
    if (deploymentEnvironment.type === "ssh") {
        return { primary: `${stringifyValue(config.username)}@${stringifyValue(config.host)}:${config.port ?? 22}`,
            secondary: config.proxy_connection_id ? `SSH → #${config.proxy_connection_id}` : undefined }
    }

    if (deploymentEnvironment.type === 'kubernetes') {
        const label = buildConnectionLabel(deploymentEnvironment)
        return { primary: label }
    }

    if (deploymentEnvironment.type === 'portainer') {
        const baseUrl = stringifyValue(config.base_url)
        const endpointId = stringifyNumericValue(config.endpoint_id)
        const endpointName = stringifyValue(config.endpoint_name)

        if (!baseUrl && !endpointId) {
            return { primary: '—' }
        }

        return {
            primary: baseUrl || '—',
            secondary: endpointId ? formatEndpointLabel(endpointName, endpointId) : undefined,
        }
    }

    const socket = stringifyValue(config.socket) || stringifyValue(config.host)
    const apiVersion = stringifyValue(config.api_version)

    return {
        primary: socket || '—',
        secondary: apiVersion || undefined,
    }
}

export function buildConnectionLabel(deploymentEnvironment: DeploymentEnvironment): string {
    const config = deploymentEnvironment.config ?? {}
    if (deploymentEnvironment.type === "ssh") return buildConnectionSummary(deploymentEnvironment).primary

    if (deploymentEnvironment.type === 'kubernetes') {
        const endpoint = stringifyValue(deploymentEnvironment.endpoint)
        const context = stringifyValue(config.context)
        const inCluster = config.in_cluster === true

        if (endpoint) {
            return endpoint
        }

        if (inCluster) {
            return 'in-cluster'
        }

        return context || '—'
    }

    if (deploymentEnvironment.type === 'portainer') {
        const baseUrl = stringifyValue(config.base_url)
        const endpointId = stringifyNumericValue(config.endpoint_id)
        const endpointName = stringifyValue(config.endpoint_name)
        return [baseUrl, endpointId ? formatEndpointLabel(endpointName, endpointId) : ''].filter(Boolean).join(' / ') || '—'
    }

    const socket = stringifyValue(config.socket) || stringifyValue(config.host)
    const apiVersion = stringifyValue(config.api_version)

    return [socket, apiVersion].filter(Boolean).join(' / ') || '—'
}

export function buildPayload(values: DeploymentEnvironmentFormValues): CreateDeploymentEnvironmentRequest {
    const config: Record<string, unknown> = {}
    if (values.type === 'ssh') {
        config.host = (values.ssh_host || '').trim()
        config.port = Number(values.ssh_port || '22')
        config.username = (values.ssh_username || '').trim()
        config.host_key = (values.ssh_host_key || '').trim()
        config.proxy_connection_id = parseOptionalPositiveInteger(values.ssh_proxy_id)
        config.allow_proxy = values.ssh_allow_proxy ?? false
    } else if (values.type === 'kubernetes') {
        assignIfFilled(config, 'context', values.context)
        if (values.namespaces.length > 0) {
            config.namespaces = values.namespaces
        }
        if (values.in_cluster) {
            config.in_cluster = true
        }
    } else if (values.type === 'portainer') {
        assignIfFilled(config, 'base_url', values.base_url)
        assignIfPositiveInteger(config, 'endpoint_id', values.endpoint_id)
        assignIfFilled(config, 'endpoint_name', values.endpoint_name)
    } else {
        assignIfFilled(config, 'socket', values.socket)
        assignIfFilled(config, 'api_version', values.api_version)
        if (values.tls_verify) {
            config.tls_verify = true
        }
    }

    return {
        name: values.name.trim(),
        type: values.type,
        enabled: values.enabled,
        description: values.description.trim() || null,
        config,
        credential_id: parseOptionalPositiveInteger(values.credential_id),
        secrets: {},
    }
}

export function buildUpdatePayload(payload: CreateDeploymentEnvironmentRequest): UpdateDeploymentEnvironmentRequest {
    const updatePayload: UpdateDeploymentEnvironmentRequest = {
        name: payload.name,
        type: payload.type,
        enabled: payload.enabled,
        description: payload.description,
        config: payload.config,
    }

    if (payload.credential_id !== undefined) {
        updatePayload.credential_id = payload.credential_id
    }
    if (Object.keys(payload.secrets).length > 0) {
        updatePayload.secrets = payload.secrets
    }

    return updatePayload
}

function stringifyValue(value: unknown): string {
    return typeof value === 'string' && value.trim() ? value : ''
}

function stringifyNumericValue(value: unknown): string {
    return typeof value === 'number' && Number.isFinite(value) ? String(value) : ''
}

function formatEndpointLabel(endpointName: string, endpointId: string): string {
    return endpointName ? `${endpointName}(#${endpointId})` : `Endpoint ${endpointId}`
}

function parseOptionalPositiveInteger(value: string | undefined): number | null {
    const normalized = (value || '').trim()
    if (!normalized) {
        return null
    }

    if (!/^\d+$/.test(normalized)) {
        return null
    }

    const numericValue = Number(normalized)
    return Number.isSafeInteger(numericValue) && numericValue > 0 ? numericValue : null
}

function assignIfFilled(target: Record<string, unknown>, key: string, value: string) {
    if (value.trim()) {
        target[key] = value.trim()
    }
}

function assignIfPositiveInteger(target: Record<string, unknown>, key: string, value: string) {
    const normalized = value.trim()
    if (!normalized || !/^\d+$/.test(normalized)) {
        return
    }

    const numericValue = Number(normalized)
    if (Number.isSafeInteger(numericValue) && numericValue > 0) {
        target[key] = numericValue
    }
}
