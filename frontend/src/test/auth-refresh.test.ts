import { afterEach, beforeEach, describe, expect, it } from "vitest"
import { createAuthMock, REFRESH_ENDPOINT } from "./api-mock"
import { AxiosError } from "axios"
import { api, apiClient } from "@/api/client"

function createMockLocation(url: string): Location {
  let currentUrl = new URL(url)

  return {
    get href() {
      return currentUrl.href
    },
    set href(value: string) {
      currentUrl = new URL(value, currentUrl.origin)
    },
    get pathname() {
      return currentUrl.pathname
    },
    set pathname(value: string) {
      currentUrl = new URL(value, currentUrl.origin)
    },
    get origin() {
      return currentUrl.origin
    },
  } as Location
}

describe("auth refresh-on-401 contract", () => {
  const originalAdapter = apiClient.defaults.adapter
  let state: ReturnType<typeof createAuthMock>
  let originalLocation: Location

  beforeEach(() => {
    localStorage.clear()
    document.cookie = "releasetracker-csrf=; max-age=0; path=/"
    originalLocation = window.location
    delete (window as { location?: Location }).location
    ;(window as { location: Location }).location = createMockLocation(originalLocation.href)
    state = createAuthMock()
    apiClient.defaults.adapter = state.adapter
  })

  afterEach(() => {
    apiClient.defaults.adapter = originalAdapter
    localStorage.clear()
    document.cookie = "releasetracker-csrf=; max-age=0; path=/"
    delete (window as { location?: Location }).location
    ;(window as { location: Location }).location = originalLocation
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
  ])("clears auth state and redirects when $failure fails", async ({ failure, protectedCalls }) => {
    state.refreshTokenValid = failure !== "refresh"
    state.protectedRequestStillUnauthorizedAfterRefresh = failure === "replay"
    document.cookie = "releasetracker-csrf=csrf-old; path=/"
    localStorage.setItem("user", "{}")
    window.location.pathname = "/trackers"

    await expect(apiClient.get("/api/protected")).rejects.toBeInstanceOf(AxiosError)

    expect(state.calls[REFRESH_ENDPOINT]).toBe(1)
    expect(state.calls["/api/protected"]).toBe(protectedCalls)
    expect(localStorage.getItem("token")).toBeNull()
    expect(localStorage.getItem("refresh_token")).toBeNull()
    expect(localStorage.getItem("user")).toBeNull()
    expect(window.location.pathname).toBe("/login")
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
