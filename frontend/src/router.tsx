import { lazy } from "react"
import { createBrowserRouter, createRoutesFromElements, Navigate, Route } from "react-router"
import App, { RequireAuth } from "@/App"
import { appBasePath } from "@/lib/base-path"
import { pageLoaders } from "@/lib/page-loaders"

export default function createAppRouter() {
  const AppLayout = lazy(() => import("@/components/layout/AppLayout"))
  const LoginPage = lazy(() => import("@/pages/Login").then(module => ({ default: module.LoginPage })))
  const NotFoundPage = lazy(() => import("@/pages/NotFound"))

  return createBrowserRouter(createRoutesFromElements(
    <Route element={<App />}>
      <Route path="/login" element={<LoginPage />} />
      <Route element={<RequireAuth />}>
        <Route element={<AppLayout />}>
          {Object.entries(pageLoaders).map(([path, load]) => <Route key={path} path={path} Component={lazy(load)} />)}
          <Route path="/notifications" element={<Navigate to="/webhooks" replace />} />
          <Route path="*" element={<NotFoundPage />} />
        </Route>
      </Route>
    </Route>,
  ), { basename: appBasePath() })
}
