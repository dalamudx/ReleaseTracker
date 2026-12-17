import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { StrictMode } from "react"
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen, waitFor } from "@testing-library/react"
import { createAuthMock, REFRESH_ENDPOINT } from "./api-mock"

vi.mock("sonner", () => ({
  Toaster: function MockToaster() {
    return null
  },
  toast: {
    info: vi.fn(),
    success: vi.fn(),
    error: vi.fn(),
  },
}))

vi.mock("@/components/layout/AppLayout", async () => {
  const { Outlet } = await import("react-router")
  return {
    default: function MockAppLayout() {
      return (
        <div data-testid="app-layout">
          <Outlet />
        </div>
      )
    },
  }
})

vi.mock("@/providers/theme-provider", () => ({
  ThemeProvider: function MockThemeProvider({ children }: { children: React.ReactNode }) {
    return <>{children}</>
  },
}))

vi.mock("@/pages/Login", () => ({
  LoginPage: function MockLoginPage() {
    return <h1>Login Page</h1>
  },
}))

vi.mock("@/pages/Trackers", () => ({
  default: function MockTrackersPage() {
    return <h1>Trackers Page</h1>
  },
}))

import { RouterProvider } from "react-router/dom"
import createAppRouter from "@/router"
import { apiClient } from "@/api/client"
import "@/i18n/config"
import { AuthProvider } from "@/providers/AuthProvider"

let router: ReturnType<typeof createAppRouter>
function renderAppAt(pathname: string, hash?: string) {
  window.history.pushState({}, "", pathname)
  if (hash) {
    window.location.hash = hash
  }

  const cache = new QueryClient()
  router = createAppRouter()
  render(
    <QueryClientProvider client={cache}>
      <AuthProvider><RouterProvider router={router} /></AuthProvider>
    </QueryClientProvider>,
  )
  return cache
}

describe("protected app auth continuity", () => {
  const originalAdapter = apiClient.defaults.adapter
  let consoleErrorSpy: ReturnType<typeof vi.spyOn>
  let state: ReturnType<typeof createAuthMock>

  beforeEach(() => {
    cleanup()
    consoleErrorSpy = vi.spyOn(console, "error").mockImplementation(() => {})
    localStorage.clear()
    document.cookie = "releasetracker-csrf=; max-age=0; path=/"
    localStorage.setItem("language", "en")
    state = createAuthMock()
    apiClient.defaults.adapter = state.adapter
  })

  afterEach(() => {
    cleanup()
    router.dispose()
    consoleErrorSpy.mockRestore()
    apiClient.defaults.adapter = originalAdapter
    localStorage.clear()
    document.cookie = "releasetracker-csrf=; max-age=0; path=/"
    window.history.pushState({}, "", "/")
  })

  it("keeps the requested protected route accessible after lazy refresh succeeds", async () => {
    document.cookie = "releasetracker-csrf=csrf-old; path=/"

    renderAppAt("/trackers")

    expect(await screen.findByText("Trackers Page")).toBeInTheDocument()
    await waitFor(() => {
      expect(window.location.pathname).toBe("/trackers")
    })

    expect(state.calls[REFRESH_ENDPOINT]).toBe(1)
    expect(state.calls["/api/auth/me"]).toBe(2)
    expect(localStorage.getItem("token")).toBeNull()
    expect(localStorage.getItem("refresh_token")).toBeNull()
  })

  it("loads the HttpOnly OIDC session without accepting URL tokens", async () => {
    state.accessTokenValid = true

    document.cookie = "releasetracker-csrf=csrf-oidc; path=/"
    renderAppAt("/trackers", "#oidc=success")

    expect(await screen.findByText("Trackers Page")).toBeInTheDocument()
    await waitFor(() => {
      expect(window.location.hash).toBe("")
      expect(window.history.state).toMatchObject({ idx: 0 })
    })

    expect(localStorage.getItem("token")).toBeNull()
    expect(localStorage.getItem("refresh_token")).toBeNull()
    expect(state.calls["/api/auth/me"]).toBe(1)
  })

  it("does not authenticate using a forged legacy token fragment", async () => {
    renderAppAt("/trackers", "#token=attacker&refresh_token=attacker-refresh")
    expect(await screen.findByText("Login Page")).toBeInTheDocument()
    expect(window.location.hash).toBe("")
    expect(localStorage.getItem("token")).toBeNull()
    expect(state.calls["/api/auth/me"]).toBeUndefined()
  })

  it("migrates an old session once even in StrictMode and erases local JWTs", async () => {
    localStorage.setItem("token", "legacy-access")
    localStorage.setItem("refresh_token", "legacy-refresh")
    window.history.pushState({}, "", "/trackers")
    router = createAppRouter()
    render(<StrictMode><QueryClientProvider client={new QueryClient()}><AuthProvider><RouterProvider router={router} /></AuthProvider></QueryClientProvider></StrictMode>)
    expect(await screen.findByText("Trackers Page")).toBeInTheDocument()
    expect(state.calls["/api/auth/browser/migrate"]).toBe(1)
    expect(localStorage.getItem("token")).toBeNull()
    expect(localStorage.getItem("refresh_token")).toBeNull()
  })

  it("unmounts protected pages and clears their queries after session expiry without another bootstrap", async () => {
    state.accessTokenValid = true
    document.cookie = "releasetracker-csrf=csrf-old; path=/"
    const cache = renderAppAt("/trackers")
    expect(await screen.findByText("Trackers Page")).toBeInTheDocument()
    cache.setQueryData(["tasks"], [1])
    state.accessTokenValid = state.refreshTokenValid = false
    await expect(apiClient.get("/api/protected")).rejects.toMatchObject({ response: { status: 401 } })
    expect(await screen.findByText("Login Page")).toBeInTheDocument()
    expect(cache.getQueryData(["tasks"])).toBeUndefined()
    expect(state.calls["/api/auth/me"]).toBe(1)
    expect(state.calls[REFRESH_ENDPOINT]).toBe(1)
  })

  it("redirects to login after refresh failure leaves the session unauthenticated", async () => {
    state.refreshTokenValid = false
    document.cookie = "releasetracker-csrf=csrf-old; path=/"
    localStorage.setItem("user", JSON.stringify({ username: "stale" }))

    renderAppAt("/trackers")

    expect(await screen.findByText("Login Page")).toBeInTheDocument()
    await waitFor(() => {
      expect(window.location.pathname).toBe("/login")
    })

    expect(state.calls[REFRESH_ENDPOINT]).toBe(1)
    expect(state.calls["/api/auth/me"]).toBe(1)
    expect(localStorage.getItem("token")).toBeNull()
    expect(localStorage.getItem("refresh_token")).toBeNull()
    expect(localStorage.getItem("user")).toBeNull()
  })
})
