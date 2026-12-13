import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { createAuthMock, REFRESH_ENDPOINT } from "./api-mock"
import { AxiosError } from "axios"
import { api, apiClient, SESSION_EXPIRED } from "@/api/client"
import { retryQuery } from "@/lib/query-policy"
describe("auth refresh-on-401 contract", () => {
  const originalAdapter = apiClient.defaults.adapter
  let state: ReturnType<typeof createAuthMock>
  const expired = vi.fn()

  beforeEach(() => {
    localStorage.clear()
    document.cookie = "releasetracker-csrf=; max-age=0; path=/"
    expired.mockClear()
    window.addEventListener(SESSION_EXPIRED, expired)
    state = createAuthMock()
    apiClient.defaults.adapter = state.adapter
  })

  afterEach(() => {
    apiClient.defaults.adapter = originalAdapter
    localStorage.clear()
    document.cookie = "releasetracker-csrf=; max-age=0; path=/"
    window.removeEventListener(SESSION_EXPIRED, expired)
  })

  it("replays the original request after a single refresh", async () => {
    document.cookie = "releasetracker-csrf=csrf-old; path=/"

    const response = await apiClient.get("/api/protected")

    expect(response.data).toEqual({ ok: true })
    expect(state.calls[REFRESH_ENDPOINT]).toBe(1)
    expect(state.calls["/api/protected"]).toBe(2)
    expect(state.refreshRequestConfig?.url).toBe(REFRESH_ENDPOINT)
    expect(state.refreshRequestConfig?.params).toBeUndefined()
    expect(state.refreshRequestConfig?.data).toBeUndefined()
    expect(state.refreshRequestConfig?.headers["X-CSRF-Token"]).toBe("csrf-old")
    expect(state.refreshRequestConfig?.headers.Authorization).toBeUndefined()
    expect(state.refreshRequestConfig?.withCredentials).toBe(true)
    expect(localStorage.getItem("token")).toBeNull()
    expect(localStorage.getItem("refresh_token")).toBeNull()
  })

  it.each([
    { failure: "refresh", protectedCalls: 1 },
    { failure: "replay", protectedCalls: 2 },
  ])("clears auth state and notifies the route guard when $failure fails", async ({ failure, protectedCalls }) => {
    state.refreshTokenValid = failure !== "refresh"
    state.protectedRequestStillUnauthorizedAfterRefresh = failure === "replay"
    document.cookie = "releasetracker-csrf=csrf-old; path=/"
    localStorage.setItem("user", "{}")

    await expect(apiClient.get("/api/protected")).rejects.toBeInstanceOf(AxiosError)

    expect(state.calls[REFRESH_ENDPOINT]).toBe(1)
    expect(state.calls["/api/protected"]).toBe(protectedCalls)
    expect(localStorage.getItem("token")).toBeNull()
    expect(localStorage.getItem("refresh_token")).toBeNull()
    expect(localStorage.getItem("user")).toBeNull()
    expect(expired).toHaveBeenCalledTimes(1)
  })

  it.each([true, false])("handles a delayed 401 without refreshing twice (success: %s)", async success => {
    document.cookie = "releasetracker-csrf=csrf-old; path=/"
    state.refreshTokenValid = success
    let release!: () => void
    const delay = new Promise<void>(resolve => { release = resolve })
    const late = apiClient.get("/api/protected", {
      adapter: async config => {
        try {
          return await state.adapter(config)
        } catch (error) {
          await delay
          throw error
        }
      },
    })
    await Promise.allSettled([apiClient.get("/api/protected")])
    release()
    if (success) await expect(late).resolves.toMatchObject({ data: { ok: true } })
    else await expect(late).rejects.toMatchObject({ response: { status: 401 } })
    expect(state.calls[REFRESH_ENDPOINT]).toBe(1)
    expect(state.calls["/api/protected"]).toBe(success ? 4 : 2)
    expect(expired).toHaveBeenCalledTimes(success ? 0 : 1)
  })

  it("does not retry authentication or permission errors, but retries other failures once", () => {
    for (const status of [401, 403, 503]) {
      const error = Object.assign(new AxiosError(), { response: { status } })
      expect(retryQuery(0, error)).toBe(status === 503)
      expect(retryQuery(1, error)).toBe(false)
    }
  })

  it("single-flights concurrent 401 refresh attempts", async () => {
    document.cookie = "releasetracker-csrf=csrf-old; path=/"

    const responses = await Promise.all([
      apiClient.get("/api/protected"),
      apiClient.get("/api/protected"),
      apiClient.get("/api/protected"),
    ])

    responses.forEach((response) => {
      expect(response.data).toEqual({ ok: true })
    })
    expect(state.calls[REFRESH_ENDPOINT]).toBe(1)
    expect(state.calls["/api/protected"]).toBe(6)
  })

  it("recovers /api/auth/me via refresh before logout", async () => {
    document.cookie = "releasetracker-csrf=csrf-old; path=/"

    const user = await api.getCurrentUser({ suppressAuthRedirect: true })

    expect(user).toMatchObject({ username: "test" })
    expect(state.calls[REFRESH_ENDPOINT]).toBe(1)
    expect(state.calls["/api/auth/me"]).toBe(2)
    expect(localStorage.getItem("token")).toBeNull()
  })
})
