import { Suspense } from "react"
import { useLocation, Navigate, Outlet } from "react-router"
import { ThemeProvider } from "@/providers/theme-provider"
import { Toaster } from "@/components/ui/sonner"
import { useAuth } from "@/context/auth-context"
import { Spinner } from "@/components/ui/spinner"

export function RequireAuth() {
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

export default function App() {
  return (
    <ThemeProvider defaultTheme="system" storageKey="vite-ui-theme">
      <Suspense fallback={
        <div className="flex min-h-dvh w-full items-center justify-center" role="status" aria-live="polite">
          <Spinner className="size-10 text-primary" />
        </div>
      }>
        <Outlet />
      </Suspense>
      <Toaster />
    </ThemeProvider>
  )
}
