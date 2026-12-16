import { useCallback, useEffect, useRef, useState } from "react"
import { Edit, Play, Plus, RefreshCw, Search, X } from "lucide-react"
import { useTranslation } from "react-i18next"
import { Link } from "react-router"

import { api } from "@/api/client"
import { isAccessDenied } from "@/lib/query-policy"
import type { ExecutorListItem } from "@/api/types"
import { ExecutorExecutionHistoryPanel } from "@/components/executors/ExecutorExecutionHistoryPanel"
import { ExecutorList } from "@/components/executors/ExecutorList"
import { ExecutorSheet } from "@/components/executors/ExecutorSheet"
import { ExecutorSnapshotsPanel } from "@/components/executors/ExecutorSnapshotsPanel"
import { Button } from "@/components/ui/button"
import { Badge } from "@/components/ui/badge"
import { Spinner } from "@/components/ui/spinner"
import {
    InputGroup,
    InputGroupAddon,
    InputGroupInput,
    InputGroupText,
} from "@/components/ui/input-group"
import {
    Sheet,
    SheetContent,
    SheetDescription,
    SheetHeader,
    SheetTitle,
} from "@/components/ui/sheet"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import {
    AlertDialog,
    AlertDialogAction,
    AlertDialogCancel,
    AlertDialogContent,
    AlertDialogDescription,
    AlertDialogFooter,
    AlertDialogHeader,
    AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import { DataPagination } from "@/components/common/DataPagination"
import { QueryErrorState } from "@/components/common/QueryErrorState"
import { usePageSize } from "@/hooks/use-page-size"
import { queryKeys, useExecutors, useDeploymentEnvironments, useSettings, useTrackers } from "@/hooks/queries"
import { usePagedSearch } from "@/hooks/use-paged-search"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"

const SYSTEM_TIMEZONE_SETTING_KEY = "system.timezone"
const EXECUTOR_RUN_POLL_INTERVAL_MS = 2000
const EXECUTOR_RUN_POLL_TIMEOUT_MS = 5 * 60 * 1000
const TERMINAL_EXECUTOR_RUN_STATUSES = new Set(["success", "failed", "skipped"])
const EXECUTOR_PREREQUISITE_PAGE = { skip: 0, limit: 1000 }

function getBrowserTimezone() {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC"
}

export default function ExecutorsPage() {
    const { t } = useTranslation()
    const connections = useDeploymentEnvironments(EXECUTOR_PREREQUISITE_PAGE)
    const sources = useTrackers(EXECUTOR_PREREQUISITE_PAGE)
    const settings = useSettings()
    const deploymentEnvironments = connections.data?.items ?? []
    const trackers = sources.data?.items ?? []
    const timezone = settings.data?.find(item => item.key === SYSTEM_TIMEZONE_SETTING_KEY)?.value
    const systemTimezone = typeof timezone === "string" && timezone.trim() ? timezone.trim() : getBrowserTimezone()
    const prerequisitesLoading = connections.isPending || sources.isPending || settings.isPending
    const prerequisiteError = connections.isError || sources.isError || settings.isError
    const [sheetOpen, setSheetOpen] = useState(false)
    const [executionHistorySheetOpen, setExecutionHistorySheetOpen] = useState(false)
    const [editingExecutorId, setEditingExecutorId] = useState<number | null>(null)
    const [deleteExecutorId, setDeleteExecutorId] = useState<number | null>(null)
    const [runExecutorId, setRunExecutorId] = useState<number | null>(null)
    const [selectedExecutorId, setSelectedExecutorId] = useState<number | null>(null)
    const [selectedExecutorSnapshot, setSelectedExecutorSnapshot] = useState<ExecutorListItem | null>(null)
    const [executionHistoryRefreshKey, setExecutionHistoryRefreshKey] = useState(0)

    const { page, setPage, search, setSearch, debouncedSearch, searchPending } = usePagedSearch()
    const [pageSize, setPageSize] = usePageSize()
    const queryClient = useQueryClient()
    const { data, isLoading: loading, isError: loadError, isFetching, isPlaceholderData, refetch } = useExecutors({
        skip: (page - 1) * pageSize,
        limit: pageSize,
        search: debouncedSearch || undefined,
    })
    const executors = data?.items ?? []
    const total = data?.total ?? 0
    const [submittingExecutorIds, setSubmittingExecutorIds] = useState<ReadonlySet<number>>(new Set())
    const submittingExecutorIdsRef = useRef(new Set<number>())
    const runPollTimeoutsRef = useRef(new Map<number, number>())
    const mountedRef = useRef(true)

    const closeExecutionHistorySheet = useCallback(() => {
        setExecutionHistorySheetOpen(false)
        setSelectedExecutorSnapshot(null)
    }, [])

    // Poll callbacks may outlive the filter that started them. Refresh the active page, not the captured one.
    const refreshExecutors = useCallback(() => queryClient.invalidateQueries({ queryKey: queryKeys.executors({}) }), [queryClient])

    useEffect(() => {
        if (prerequisiteError || loadError) toast.error(t('executors.toasts.loadFailed'))
    }, [prerequisiteError, loadError, t])
    const handleAdd = () => {
        closeExecutionHistorySheet()
        setEditingExecutorId(null)
        setSheetOpen(true)
    }

    const handleEdit = (executorId: number) => {
        closeExecutionHistorySheet()
        setEditingExecutorId(executorId)
        setSheetOpen(true)
    }

    const handleOpenExecutionHistory = (executorId: number) => {
        const executor = executors.find((item) => item.id === executorId) ?? null
        setSheetOpen(false)
        setSelectedExecutorId(executorId)
        setSelectedExecutorSnapshot(executor)
        setExecutionHistorySheetOpen(true)
    }


    const pollExecutorRun = useCallback((executorId: number, run: Awaited<ReturnType<typeof api.runExecutor>>) => {
        if (!mountedRef.current) return
        const timers = runPollTimeoutsRef.current
        window.clearTimeout(timers.get(executorId))
        const startedAt = Date.now()

        const poll = async () => {
            let finished = false
            try {
                if ("task_id" in run) {
                    const task = await api.getTask(run.task_id)
                    finished = !["queued", "running", "retry_wait"].includes(task.state)
                } else {
                    const { latest_run } = await api.getExecutor(executorId)
                    finished = latest_run?.id === run.run_id && TERMINAL_EXECUTOR_RUN_STATUSES.has(latest_run.status)
                }
            } catch (error) {
                if (isAccessDenied(error)) {
                    if (timers.get(executorId) === timeout) timers.delete(executorId)
                    return
                }
                console.error("Failed to poll executor run", error)
            }
            // A newer submission or unmount can retire this poll while the request is in flight.
            if (timers.get(executorId) !== timeout) return
            if (finished || Date.now() - startedAt >= EXECUTOR_RUN_POLL_TIMEOUT_MS) {
                timers.delete(executorId)
                if (finished) {
                    void refreshExecutors()
                    setExecutionHistoryRefreshKey((value) => value + 1)
                }
                return
            }
            timeout = window.setTimeout(poll, EXECUTOR_RUN_POLL_INTERVAL_MS)
            timers.set(executorId, timeout)
        }

        let timeout = window.setTimeout(poll, EXECUTOR_RUN_POLL_INTERVAL_MS)
        timers.set(executorId, timeout)
    }, [refreshExecutors])

    useEffect(() => {
        mountedRef.current = true
        const runPollTimeouts = runPollTimeoutsRef.current
        return () => {
            mountedRef.current = false
            for (const timeout of runPollTimeouts.values()) {
                window.clearTimeout(timeout)
            }
            runPollTimeouts.clear()
        }
    }, [])

    const handleRollbackQueued = useCallback(() => {
        void queryClient.invalidateQueries({ queryKey: ["tasks", "page"] })
        void refreshExecutors()
        setExecutionHistoryRefreshKey((value) => value + 1)
        setTimeout(() => {
            void refreshExecutors()
            setExecutionHistoryRefreshKey((value) => value + 1)
        }, 2000)
    }, [queryClient, refreshExecutors])

    const findExecutor = (id: number) => executors.find(item => item.id === id) ?? (selectedExecutorSnapshot?.id === id ? selectedExecutorSnapshot : null)
    const runTarget = runExecutorId === null ? null : findExecutor(runExecutorId)
    const canConfirmRun = runExecutorId !== null && runTarget?.enabled && !runTarget.invalid_config_error && !submittingExecutorIds.has(runExecutorId)

    const handleRun = (executorId: number) => {
        if (submittingExecutorIdsRef.current.has(executorId)) return
        const executor = findExecutor(executorId)
        if (!executor?.enabled) {
            toast.error(t('executors.toasts.runDisabled'))
            return
        }
        if (!executor.invalid_config_error) setRunExecutorId(executorId)
    }

    const handleConfirmRun = () => {
        if (!canConfirmRun || submittingExecutorIdsRef.current.has(runExecutorId)) return
        const executorId = runExecutorId

        submittingExecutorIdsRef.current.add(executorId)
        setSubmittingExecutorIds(new Set(submittingExecutorIdsRef.current))
        const toastId = toast.loading(t('executors.toasts.runSubmitting'))
        void api.runExecutor(executorId).then((response) => {
            if ("task_id" in response) {
                void queryClient.invalidateQueries({ queryKey: ["tasks", "page"] })
                toast.info(t("tasks.submitted", { name: runTarget.name, operation: t("tasks.kind.deploy") }), { id: toastId })
                setSelectedExecutorId(executorId)
                pollExecutorRun(executorId, response)
                return
            }
            const message = response.status === "queued"
                ? t('executors.toasts.runQueued')
                : t('executors.toasts.runStarted')
            toast.success(message, { id: toastId })
            setSelectedExecutorId(executorId)
            setSelectedExecutorSnapshot(runTarget)
            setExecutionHistoryRefreshKey((value) => value + 1)
            void refreshExecutors()
            pollExecutorRun(executorId, response)
        }).catch((error: unknown) => {
            console.error('Failed to run executor', error)
            const detail = (error as { response?: { data?: { detail?: string } } })?.response?.data?.detail
            const message = typeof detail === "string" && /^Executor \d+ is disabled$/.test(detail)
                ? t('executors.toasts.runDisabled')
                : typeof detail === "string" && /^Executor \d+ is already running$/.test(detail)
                    ? t('executors.toasts.runAlreadyRunning')
                    : detail || t('executors.toasts.runFailed')
            toast.error(message, { id: toastId })
        }).finally(() => {
            submittingExecutorIdsRef.current.delete(executorId)
            if (mountedRef.current) setSubmittingExecutorIds(new Set(submittingExecutorIdsRef.current))
        })
    }

    const handleConfirmDelete = async () => {
        if (deleteExecutorId === null) {
            return
        }

        try {
            if (selectedExecutorId === deleteExecutorId) {
                closeExecutionHistorySheet()
                setSelectedExecutorId(null)
            }
            await api.deleteExecutor(deleteExecutorId)
            await refreshExecutors()
            toast.success(t('common.deleted'))
        } catch (error) {
            console.error('Failed to delete executor', error)
            toast.error(t('common.deleteFailed'))
        } finally {
            setDeleteExecutorId(null)
        }
    }

    const selectedExecutor = executors.find((executor) => executor.id === selectedExecutorId) ?? selectedExecutorSnapshot
    const canViewSnapshots = selectedExecutor?.id != null

    const hasDeploymentEnvironments = deploymentEnvironments.length > 0
    const hasTrackers = trackers.length > 0
    const addDisabled = prerequisitesLoading || !hasDeploymentEnvironments || !hasTrackers
    const prerequisiteState = loading || prerequisitesLoading || prerequisiteError
        ? null
        : !hasDeploymentEnvironments && !hasTrackers
            ? 'both'
            : !hasDeploymentEnvironments
                ? 'deploymentEnvironment'
                : !hasTrackers
                    ? 'tracker'
                    : null

    return (
        <div className="flex h-full min-h-0 flex-col gap-4">
            {/* Toolbar — 搜索 + 统计与操作 */}
            <div className="flex flex-none flex-col gap-2.5 rounded-lg border border-border/60 bg-card/60 p-3 shadow-xs sm:flex-row sm:flex-wrap sm:items-center sm:justify-between">
                <div className="flex flex-1 flex-wrap items-center gap-2">
                    {/* 搜索框 */}
                    <div className="w-full sm:w-80">
                        <InputGroup>
                            <InputGroupAddon align="inline-start">
                                <InputGroupText>
                                    <Search className="h-4 w-4" />
                                </InputGroupText>
                            </InputGroupAddon>
                            <InputGroupInput
                                placeholder={t("executors.searchPlaceholder")}
                                aria-label={t("executors.searchPlaceholder")}
                                value={search}
                                onChange={(event) => setSearch(event.target.value)}
                            />
                            {search ? (
                                <InputGroupAddon align="inline-end">
                                    <Button
                                        variant="ghost"
                                        size="icon"
                                        className="h-6 w-6"
                                        onClick={() => setSearch("")}
                                        aria-label={t("common.clear")}
                                        title={t("common.clear")}
                                    >
                                        <X className="h-3.5 w-3.5" />
                                    </Button>
                                </InputGroupAddon>
                            ) : null}
                        </InputGroup>
                    </div>
                </div>
                <div className="flex items-center gap-2 self-end sm:self-center">
                    <span className="hidden text-xs text-muted-foreground sm:inline-block">
                        {t("executors.totalCount", { count: total })}
                    </span>
                    <Button variant="outline" size="icon" className="h-9 w-9" disabled={isFetching} aria-label={t('executors.refresh')} onClick={() => {
                        void refetch()
                        if (connections.isError) void connections.refetch()
                        if (sources.isError) void sources.refetch()
                        if (settings.isError) void settings.refetch()
                        setExecutionHistoryRefreshKey(value => value + 1)
                    }}>
                        {isFetching ? <Spinner className="size-4" /> : <RefreshCw className="size-4" />}
                    </Button>
                    <Button className="h-9 shadow-xs" onClick={handleAdd} disabled={addDisabled}>
                        <Plus className="h-4 w-4" /> {t('executors.addNew')}
                    </Button>
                </div>
            </div>

            {prerequisiteState ? (
                <div className="rounded-lg border border-dashed border-border/60 bg-card/80 p-4">
                    <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
                        <div className="space-y-1">
                            <div className="text-sm font-semibold">
                                {t(`executors.prerequisites.${prerequisiteState}.title`)}
                            </div>
                            <p className="max-w-2xl text-sm text-muted-foreground">
                                {t(`executors.prerequisites.${prerequisiteState}.description`)}
                            </p>
                        </div>

                        <div className="flex flex-wrap gap-2">
                            {!hasDeploymentEnvironments ? (
                                <Button asChild>
                                    <Link to="/deployment-environments">
                                        {t('executors.prerequisites.actions.deploymentEnvironments')}
                                    </Link>
                                </Button>
                            ) : null}
                            {!hasTrackers ? (
                                <Button asChild variant={!hasDeploymentEnvironments ? 'outline' : 'default'}>
                                    <Link to="/trackers">
                                        {t('executors.prerequisites.actions.trackers')}
                                    </Link>
                                </Button>
                            ) : null}
                        </div>
                    </div>
                </div>
            ) : null}

            <div className="flex min-h-0 flex-1 flex-col gap-3" inert={searchPending || isPlaceholderData} aria-busy={isFetching}>
                {loadError && !data ? (
                    <QueryErrorState onRetry={() => void refetch()} />
                ) : (
                    <>
                        <ExecutorList
                            executors={executors}
                            loading={loading}
                            onEdit={handleEdit}
                            onDelete={setDeleteExecutorId}
                            onRun={handleRun}
                            onViewExecutionHistory={handleOpenExecutionHistory}
                            selectedExecutorId={selectedExecutorId}
                            onSelect={handleOpenExecutionHistory}
                            submittingExecutorIds={submittingExecutorIds}
                        />

                        <DataPagination
                            page={page}
                            pageSize={pageSize}
                            total={total}
                            onPageChange={setPage}
                            onPageSizeChange={setPageSize}
                            onBeforeChange={closeExecutionHistorySheet}
                        />
                    </>
                )}
            </div>

            <ExecutorSheet
                open={sheetOpen}
                onOpenChange={setSheetOpen}
                executorId={editingExecutorId}
                deploymentEnvironments={deploymentEnvironments}
                trackers={trackers}
                systemTimezone={systemTimezone}
                onSuccess={refreshExecutors}
            />

            <Sheet
                open={executionHistorySheetOpen}
                onOpenChange={(open) => {
                    if (!open) {
                        closeExecutionHistorySheet()
                        return
                    }
                    setExecutionHistorySheetOpen(true)
                }}
            >
                <SheetContent side="right" className="flex w-full flex-col border-l sm:max-w-4xl">
                    <SheetHeader className="border-b border-border/60 pb-4">
                        <SheetTitle className="break-words pr-8">{selectedExecutor?.name ?? t('executors.history.title')}</SheetTitle>
                        <SheetDescription>
                            {selectedExecutor ? t('executors.history.description') : t('executors.history.emptySelection')}
                        </SheetDescription>
                        {selectedExecutor?.id && (
                            <div className="flex flex-wrap items-center gap-2 pt-1">
                                <Badge variant="outline">{selectedExecutor.deployment_environment_type.toUpperCase()}</Badge>
                                <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground" title={selectedExecutor.deployment_environment_name ?? undefined}>{selectedExecutor.deployment_environment_name}</span>
                                <Button variant="outline" size="sm" disabled={submittingExecutorIds.has(selectedExecutor.id)} onClick={() => handleEdit(selectedExecutor.id!)}><Edit className="size-3.5" />{t('common.edit')}</Button>
                                <Button size="sm" disabled={!selectedExecutor.enabled || Boolean(selectedExecutor.invalid_config_error) || submittingExecutorIds.has(selectedExecutor.id)} onClick={() => handleRun(selectedExecutor.id!)}>
                                    {submittingExecutorIds.has(selectedExecutor.id) ? <Spinner className="size-3.5" /> : <Play className="size-3.5" />}{t('executors.actions.runNow')}
                                </Button>
                            </div>
                        )}
                    </SheetHeader>

                    <Tabs defaultValue="history" className="flex min-h-0 flex-1 flex-col px-4 pt-3 sm:px-6">
                        <TabsList className="shrink-0 self-start">
                            <TabsTrigger value="history">{t('executors.history.title')}</TabsTrigger>
                            {canViewSnapshots ? (
                                <TabsTrigger value="snapshots">{t('executors.snapshots.tab')}</TabsTrigger>
                            ) : null}
                        </TabsList>
                        <TabsContent
                            value="history"
                            className="mt-3 min-h-0 flex-1 overflow-y-auto pb-4 data-[state=inactive]:hidden"
                        >
                            <ExecutorExecutionHistoryPanel executor={selectedExecutor} refreshKey={executionHistoryRefreshKey} />
                        </TabsContent>
                        {canViewSnapshots ? (
                            <TabsContent
                                value="snapshots"
                                className="mt-3 min-h-0 flex-1 overflow-hidden pb-4 data-[state=inactive]:hidden"
                            >
                                <ExecutorSnapshotsPanel
                                    key={selectedExecutor.id}
                                    executor={selectedExecutor}
                                    refreshKey={executionHistoryRefreshKey}
                                    onRollbackQueued={handleRollbackQueued}
                                />
                            </TabsContent>
                        ) : null}
                    </Tabs>
                </SheetContent>
            </Sheet>

            <AlertDialog open={runExecutorId !== null} onOpenChange={(open) => !open && setRunExecutorId(null)}>
                <AlertDialogContent>
                    <AlertDialogHeader>
                        <AlertDialogTitle className="[overflow-wrap:anywhere]">{t('executors.actions.runTitle', { name: runTarget?.name })}</AlertDialogTitle>
                        <AlertDialogDescription>{t('executors.actions.runDescription')}</AlertDialogDescription>
                    </AlertDialogHeader>
                    <AlertDialogFooter>
                        <AlertDialogCancel>{t('common.cancel')}</AlertDialogCancel>
                        <AlertDialogAction disabled={!canConfirmRun} onClick={handleConfirmRun}>
                            {t('executors.actions.runNow')}
                        </AlertDialogAction>
                    </AlertDialogFooter>
                </AlertDialogContent>
            </AlertDialog>
            <AlertDialog open={deleteExecutorId !== null} onOpenChange={(open) => !open && setDeleteExecutorId(null)}>
                <AlertDialogContent>
                    <AlertDialogHeader>
                        <AlertDialogTitle>{t('common.confirm')}</AlertDialogTitle>
                        <AlertDialogDescription>{t('executors.deleteConfirm')}</AlertDialogDescription>
                    </AlertDialogHeader>
                    <AlertDialogFooter>
                        <AlertDialogCancel>{t('common.cancel')}</AlertDialogCancel>
                        <AlertDialogAction onClick={handleConfirmDelete}>{t('common.confirm')}</AlertDialogAction>
                    </AlertDialogFooter>
                </AlertDialogContent>
            </AlertDialog>
        </div>
    )
}
