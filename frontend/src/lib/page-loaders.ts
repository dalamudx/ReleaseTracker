export const pageLoaders = {
    "/": () => import("@/pages/Dashboard"),
    "/trackers": () => import("@/pages/Trackers"),
    "/tasks": () => import("@/pages/Tasks"),
    "/executors": () => import("@/pages/Executors"),
    "/deployment-environments": () => import("@/pages/DeploymentEnvironments"),
    "/history": () => import("@/pages/History"),
    "/credentials": () => import("@/pages/Credentials"),
    "/webhooks": () => import("@/pages/Webhooks"),
    "/settings": () => import("@/pages/SystemSettings").then(m => ({ default: m.SystemSettingsPage })),
}

export function preloadPage(path: keyof typeof pageLoaders) {
    // Speculative loads may fail offline. Navigation still uses the normal lazy loader.
    void pageLoaders[path]().catch(() => {})
}
