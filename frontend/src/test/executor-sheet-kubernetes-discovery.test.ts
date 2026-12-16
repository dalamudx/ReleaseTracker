import { describe, expect, it } from "vitest"

import type { DeploymentEnvironment } from "@/api/types"
import { createDeploymentEnvironment as makeConnection } from "./factories"
import {
  buildExecutorTargetDiscoveryParams,
  getConfiguredKubernetesNamespaces,
} from "@/components/executors/executorSheetHelpers"

function createDeploymentEnvironment(overrides: Partial<DeploymentEnvironment> = {}) {
  return makeConnection({ name: "k8s-prod", type: "kubernetes", config: { namespaces: ["apps"] }, ...overrides })
}

describe("ExecutorSheet Kubernetes discovery helpers", () => {
  it("uses only configured Kubernetes namespaces without default fallback", () => {
    expect(getConfiguredKubernetesNamespaces(createDeploymentEnvironment())).toEqual(["apps"])
    expect(
      getConfiguredKubernetesNamespaces(
        createDeploymentEnvironment({ config: { namespaces: [" apps ", "monitoring", "apps"] } }),
      ),
    ).toEqual(["apps", "monitoring"])
    expect(
      getConfiguredKubernetesNamespaces(createDeploymentEnvironment({ config: { namespace: " prod " } })),
    ).toEqual(["prod"])
    expect(getConfiguredKubernetesNamespaces(createDeploymentEnvironment({ config: {} }))).toEqual([])
  })

  it("passes namespace params only for Kubernetes target discovery", () => {
    expect(buildExecutorTargetDiscoveryParams(createDeploymentEnvironment(), "apps")).toEqual({
      namespace: "apps",
    })
    expect(
      buildExecutorTargetDiscoveryParams(
        createDeploymentEnvironment({ type: "docker", config: { socket: "unix:///var/run/docker.sock" } }),
        "apps",
      ),
    ).toBeUndefined()
  })
})
