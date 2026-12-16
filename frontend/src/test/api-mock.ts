import { AxiosError, type AxiosAdapter, type AxiosResponse, type InternalAxiosRequestConfig } from "axios"
import { vi } from "vitest"
import type { api } from "@/api/client"

/** Fresh task API mocks per test module, with a default rows-to-page bridge. */
export function createTaskApiMock() {
  const getTasks = vi.fn<typeof api.getTasks>()
  const getTaskPage = vi.fn<typeof api.getTaskPage>(async params => {
    const items = await getTasks(params)
    return { items, total: items.length }
  })
  return {
    getTasks,
    getTaskPage,
    getTask: vi.fn<typeof api.getTask>(),
    getDeploymentPlan: vi.fn<typeof api.getDeploymentPlan>(),
    approveDeployment: vi.fn<typeof api.approveDeployment>(),
    cancelTask: vi.fn<typeof api.cancelTask>(),
    runTaskNow: vi.fn<typeof api.runTaskNow>(),
    retryTask: vi.fn<typeof api.retryTask>(),
    resolveTask: vi.fn<typeof api.resolveTask>(),
    resolveFailure: vi.fn<typeof api.resolveFailure>(),
    recheckTask: vi.fn<typeof api.recheckTask>(),
    recheckBaseline: vi.fn<typeof api.recheckBaseline>(),
    clearFinishedTasks: vi.fn<typeof api.clearFinishedTasks>(),
  }
}

export const REFRESH_ENDPOINT = "/api/auth/browser/refresh"

export function createAuthMock() {
  const state = {
    accessTokenValid: false,
    refreshTokenValid: true,
    protectedRequestStillUnauthorizedAfterRefresh: false,
    calls: {} as Record<string, number>,
    refreshRequestConfig: null as InternalAxiosRequestConfig | null,
  }
  const adapter: AxiosAdapter = async config => {
    const path = new URL(config.url ?? "", window.location.origin).pathname
    state.calls[path] = (state.calls[path] ?? 0) + 1
    const response = (data: unknown, status = 200): AxiosResponse => ({
      config, data, status, headers: {}, statusText: status === 200 ? "OK" : "Unauthorized",
    })
    const unauthorized = (detail: string) => new AxiosError(
      "Unauthorized", "401", config, undefined, response({ detail }, 401),
    )

    if (path === REFRESH_ENDPOINT || path === "/api/auth/browser/migrate") {
      const refresh = path === REFRESH_ENDPOINT
      if (refresh) {
        state.refreshRequestConfig = config
        if (!state.refreshTokenValid) throw unauthorized("refresh invalid")
      }
      state.accessTokenValid = true
      document.cookie = `releasetracker-csrf=csrf-${refresh ? "next" : "migrated"}; path=/`
      return response({ user: { id: 1, username: "test" } })
    }
    if (path === "/api/auth/me") {
      if (!state.accessTokenValid) throw unauthorized("expired")
      return response({ id: 1, username: "test", email: "test@example.com" })
    }
    if (path === "/api/protected" && (!state.accessTokenValid || state.protectedRequestStillUnauthorizedAfterRefresh)) {
      throw unauthorized("expired")
    }
    return response({ ok: true })
  }
  return Object.assign(state, { adapter })
}
