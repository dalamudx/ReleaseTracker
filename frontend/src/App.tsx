import { Suspense, lazy } from "react"
import { BrowserRouter, Routes, Route, useLocation, Navigate, Outlet } from "react-router"
import { ThemeProvider } from "@/providers/theme-provider"
import { Toaster } from "@/components/ui/sonner"
import { useAuth } from "@/context/auth-context"
import { Spinner } from "@/components/ui/spinner"
import { appBasePath } from "@/lib/base-path"
import { pageLoaders } from "@/lib/page-loaders"

// Lazy load layout and pages
const AppLayout = lazy(() => import("@/components/layout/AppLayout"))
const pages = Object.entries(pageLoaders).map(([path, load]) => ({ path, Page: lazy(load) }))
const LoginPage = lazy(() => import("@/pages/Login").then(module => ({ default: module.LoginPage })))
const NotFoundPage = lazy(() => import("@/pages/NotFound"))


function RequireAuth() {
  const { isAuthenticated, isLoading } = useAuth()
  const location = useLocation()

  if (isLoading) {
    return (
      <div className="flex min-h-dvh items-center justify-center" role="status" aria-live="polite">
        <Spinner className="size-10 text-primary" />
      </div>
    )
  }

  if (!isAuthenticated) {
    return <Navigate to="/login" replace state={{ from: location }} />
  }

  return <Outlet />

}

function App() {
  return (
    <ThemeProvider defaultTheme="system" storageKey="vite-ui-theme">
      <BrowserRouter basename={appBasePath()}>
        <Suspense fallback={
          <div className="flex min-h-dvh w-full items-center justify-center" role="status" aria-live="polite">
            <Spinner className="size-10 text-primary" />
          </div>
        }>
        <Routes>
          <Route path="/login" element={<LoginPage />} />

          <Route element={<RequireAuth />}>
            <Route element={<AppLayout />}>
              {pages.map(({ path, Page }) => <Route key={path} path={path} element={<Page />} />)}
              <Route path="/notifications" element={<Navigate to="/webhooks" replace />} />
              <Route path="*" element={<NotFoundPage />} />
            </Route>
          </Route>
        </Routes>
        </Suspense>
      </BrowserRouter>
      <Toaster />
    </ThemeProvider>
  )
}

export default App
