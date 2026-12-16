import { queryOptions } from "@tanstack/react-query"
import { isAccessDenied } from "@/lib/query-policy"
import { api } from "@/api/client"
import { isActiveTask } from "@/api/task-types"
import { TASK_NOTIFICATION_PAGE_SIZE } from "@/lib/task-notifications"

const activeInterval = 5_000

function pollInterval(error: Error | null, active: boolean) {
    if (isAccessDenied(error)) return false
    return active ? activeInterval : 30_000
}

export function taskPageOptions({ state = "all", kind = "all", skip = 0, limit = TASK_NOTIFICATION_PAGE_SIZE, search = "" } = {}) {
    return queryOptions({
        queryKey: ["tasks", "page", { state, kind, skip, limit, search }],
        queryFn: ({ signal }) => api.getTaskPage({
            category: state === "all" ? undefined : state,
            kind: kind === "all" ? undefined : kind,
            offset: skip,
            limit,
            search: search || undefined,
        }, signal),
        staleTime: activeInterval,
        refetchInterval: ({ state }) => pollInterval(state.error, !!state.data?.items.some(task => isActiveTask(task.state) || task.failure_status === "processing")),
    })
}

export function taskDetailOptions(id: number | null) {
    return queryOptions({
        queryKey: ["tasks", id],
        queryFn: () => api.getTask(id!),
        enabled: id !== null,
        staleTime: activeInterval,
        refetchInterval: ({ state }) => pollInterval(state.error, !!state.data && (isActiveTask(state.data.state) || state.data.failure_status === "processing")),
    })
}
