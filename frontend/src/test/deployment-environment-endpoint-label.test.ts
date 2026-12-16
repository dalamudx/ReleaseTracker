import { describe, expect, it } from "vitest"

import type { DeploymentEnvironment } from "@/api/types"
import { buildConnectionLabel, buildConnectionSummary } from "@/components/deployment-environments/deploymentEnvironmentHelpers"

function buildDeploymentEnvironment(overrides: Partial<DeploymentEnvironment>): DeploymentEnvironment {
    return {
        id: overrides.id ?? 1,
        name: overrides.name ?? "runtime",
        type: overrides.type ?? "kubernetes",
        enabled: overrides.enabled ?? true,
        config: overrides.config ?? {},
        secrets: overrides.secrets ?? {},
        endpoint: overrides.endpoint ?? null,
        description: overrides.description ?? null,
    }
}

describe("buildConnectionLabel", () => {
    it("prefers kubeconfig server endpoint over namespace/context for kubernetes runtimes", () => {
        const deploymentEnvironment = buildDeploymentEnvironment({
            type: "kubernetes",
            endpoint: "https://10.43.0.1:6443",
            config: { context: "production", namespace: "apps" },
        })

        expect(buildConnectionLabel(deploymentEnvironment)).toBe("https://10.43.0.1:6443")
    })

    it("falls back to in-cluster when no endpoint is available", () => {
        const deploymentEnvironment = buildDeploymentEnvironment({
            type: "kubernetes",
            endpoint: null,
            config: { in_cluster: true, namespace: "apps" },
        })

        expect(buildConnectionLabel(deploymentEnvironment)).toBe("in-cluster")
    })

    it("keeps non-kubernetes endpoint behavior unchanged", () => {
        const deploymentEnvironment = buildDeploymentEnvironment({
            type: "docker",
            config: { socket: "unix:///var/run/docker.sock", api_version: "v1.41" },
        })

        expect(buildConnectionLabel(deploymentEnvironment)).toBe("unix:///var/run/docker.sock / v1.41")
    })

    it("shows base url and endpoint name for portainer runtimes", () => {
        const deploymentEnvironment = buildDeploymentEnvironment({
            type: "portainer",
            config: { base_url: "https://portainer.example.com", endpoint_id: 3, endpoint_name: "edge" },
        })

        expect(buildConnectionLabel(deploymentEnvironment)).toBe("https://portainer.example.com / edge(#3)")
        expect(buildConnectionSummary(deploymentEnvironment)).toEqual({
            primary: "https://portainer.example.com",
            secondary: "edge(#3)",
        })
    })
})
