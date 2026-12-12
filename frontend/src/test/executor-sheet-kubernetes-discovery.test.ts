import { describe, expect, it } from "vitest"

import type { RuntimeConnection } from "@/api/types"
import { createRuntimeConnection as makeConnection } from "./factories"
import {
  buildExecutorTargetDiscoveryParams,
  getConfiguredKubernetesNamespaces,
} from "@/components/executors/executorSheetHelpers"

function createRuntimeConnection(overrides: Partial<RuntimeConnection> = {}) {
  return makeConnection({ name: "k8s-prod", type: "kubernetes", config: { namespaces: ["apps"] }, ...overrides })
}

describe("ExecutorSheet Kubernetes discovery helpers", () => {
  it("uses only configured Kubernetes namespaces without default fallback", () => {
    expect(getConfiguredKubernetesNamespaces(createRuntimeConnection())).toEqual(["apps"])
    expect(
      getConfiguredKubernetesNamespaces(
        createRuntimeConnection({ config: { namespaces: [" apps ", "monitoring", "apps"] } }),
      ),
    ).toEqual(["apps", "monitoring"])
    expect(
      getConfiguredKubernetesNamespaces(createRuntimeConnection({ config: { namespace: " prod " } })),
    ).toEqual(["prod"])
    expect(getConfiguredKubernetesNamespaces(createRuntimeConnection({ config: {} }))).toEqual([])
  })

  it("passes namespace params only for Kubernetes target discovery", () => {
    expect(buildExecutorTargetDiscoveryParams(createRuntimeConnection(), "apps")).toEqual({
      namespace: "apps",
    })
    expect(
      buildExecutorTargetDiscoveryParams(
        createRuntimeConnection({ type: "docker", config: { socket: "unix:///var/run/docker.sock" } }),
        "apps",
      ),
    ).toBeUndefined()
  })
})
