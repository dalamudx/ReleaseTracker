import { useEffect, useRef, useState } from "react"
import { useSearchParams } from "react-router"
import type { CSSProperties, KeyboardEvent as ReactKeyboardEvent, PointerEvent as ReactPointerEvent } from "react"
import { Plus, RefreshCw, Search, X } from "lucide-react"
import { useTranslation } from "react-i18next"

import { Button } from "@/components/ui/button"
import {
    InputGroup,
    InputGroupAddon,
    InputGroupInput,
    InputGroupText,
} from "@/components/ui/input-group"
import { TrackerDetail } from "@/components/trackers/TrackerDetail"
import { TrackerList } from "@/components/trackers/TrackerList"
import { TrackerDialog } from "@/components/trackers/TrackerDialog"
import { boundExecutorLabels } from "@/components/trackers/trackerDialogHelpers"
import { toast } from "sonner"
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
import { usePageSize } from "@/hooks/use-page-size"
import { usePagedSearch } from "@/hooks/use-paged-search"
import {
    useCheckTracker,
    useDeleteTracker,
    useTrackers,
} from "@/hooks/queries"
import { useQueryClient } from "@tanstack/react-query"

const TRACKER_LIST_WIDTH_STORAGE_KEY = "settings.trackers.listWidthPercent"
const DEFAULT_TRACKER_LIST_WIDTH = 38
const MIN_TRACKER_LIST_WIDTH = 28
const MAX_TRACKER_LIST_WIDTH = 55

function clampTrackerListWidth(value: number): number {
    return Math.min(MAX_TRACKER_LIST_WIDTH, Math.max(MIN_TRACKER_LIST_WIDTH, value))
}

function getInitialTrackerListWidth(): number {
    if (typeof window === "undefined") return DEFAULT_TRACKER_LIST_WIDTH
    const storedValue = Number.parseFloat(window.localStorage.getItem(TRACKER_LIST_WIDTH_STORAGE_KEY) ?? "")
    return Number.isFinite(storedValue)
        ? clampTrackerListWidth(storedValue)
        : DEFAULT_TRACKER_LIST_WIDTH
}

function getInitialTrackerSearchParam(): string | null {
    if (typeof window === "undefined") return null
    try {
        const params = new URLSearchParams(window.location.search)
        return params.get("tracker") || params.get("name")
    } catch {
        return null
    }
}

export default function TrackersPage() {
    const { t } = useTranslation()
    const queryClient = useQueryClient()

    const [params, setParams] = useSearchParams()
    const failed = params.get("failed") === "true"
    const initialTrackerParam = getInitialTrackerSearchParam()
    const [dialogOpen, setDialogOpen] = useState(false)
    const [editingTracker, setEditingTracker] = useState<string | null>(null)
    const [selectedTrackerName, setSelectedTrackerName] = useState<string | null>(initialTrackerParam)
    const [mobileDetailOpen, setMobileDetailOpen] = useState(Boolean(initialTrackerParam))
    const [detailRefreshKey, setDetailRefreshKey] = useState(0)
    const [deleteName, setDeleteName] = useState<string | null>(null)
    const [trackerListWidth, setTrackerListWidth] = useState(getInitialTrackerListWidth)
    const [resizingPanels, setResizingPanels] = useState(false)

    useEffect(() => {
        const handlePopState = () => {
            const trackerParam = getInitialTrackerSearchParam()
            if (trackerParam) {
                setSelectedTrackerName(trackerParam)
                setMobileDetailOpen(true)
            }
        }
        window.addEventListener("popstate", handlePopState)
        return () => window.removeEventListener("popstate", handlePopState)
    }, [])
    const splitPaneRef = useRef<HTMLDivElement>(null)
    const trackerListWidthRef = useRef(trackerListWidth)

    // Pagination state
    const { page, setPage, search, setSearch, debouncedSearch, searchPending } = usePagedSearch()
    const [pageSize, setPageSize] = usePageSize()

    const skip = (page - 1) * pageSize

    // Use React Query to fetch the Trackers list with 30-second cache.
    const { data, isLoading: loading, isFetching, isPlaceholderData, refetch } = useTrackers({
        skip,
        limit: pageSize,
        search: debouncedSearch || undefined,
        failed: failed || undefined,
    }, true)
    const trackers = data?.items ?? []
    const total = data?.total ?? 0
    const selectedTracker = trackers.find(item => item.name === selectedTrackerName) ?? trackers[0]
    const visibleSelectedTrackerName = selectedTracker?.name ?? null

    const deleteTracker = useDeleteTracker()
    const checkTracker = useCheckTracker()

    const handleAdd = () => {
        setEditingTracker(null)
        setDialogOpen(true)
    }

    const handleEdit = (name: string) => {
        setEditingTracker(name)
        setDialogOpen(true)
    }

    const handleConfirmDelete = async () => {
        if (!deleteName) return
        try {
            await deleteTracker.mutateAsync(deleteName)
            if (selectedTrackerName === deleteName) {
                setSelectedTrackerName(null)
                setMobileDetailOpen(false)
            }
            toast.success(t("common.deleted"))
        } catch (error) {
            console.error("Failed to delete tracker", error)
            const executors = boundExecutorLabels(error)
            toast.error(executors ? t("tracker.errors.boundSources", { executors }) : t("common.deleteFailed"))
        } finally {
            setDeleteName(null)
        }
    }

    const handleCheck = async (name: string) => {
        const toastId = toast.loading(t("common.checkSubmitting"))
        try {
            const status = await checkTracker.mutateAsync(name)
            if ("task_id" in status) {
                toast.info(t("tasks.submitted", { name, operation: t("tasks.kind.fetch") }), { id: toastId })
                return
            }

            if (status.manual_check_outcome === "skipped") {
                const message = status.manual_check_reason === "cooldown"
                    ? t("common.checkSkippedCooldown")
                    : status.manual_check_reason === "already_running"
                        ? t("common.checkSkippedAlreadyRunning")
                        : t("common.checkSkipped")
                toast.info(message, { id: toastId })
                return
            }

            if (status.manual_check_outcome === "failed") {
                toast.error(`${t("common.checkFailed")}: ${status.error || t("common.unexpectedError")}`, { id: toastId })
                return
            }

            if (status.error) {
                toast.warning(`${t("common.checkCompletedWithWarnings")}: ${status.error}`, { id: toastId })
                return
            }

            toast.success(t("common.checkCompleted"), { id: toastId })
        } catch (error: unknown) {
            console.error("Failed to check tracker", error)
            const detail = (error as { response?: { data?: { detail?: string } } })?.response?.data?.detail
                || (error as Error).message
                || t("common.checkFailed")
            toast.error(`${t("common.checkFailed")}: ${detail}`, { id: toastId })
        }
    }

    const updateTrackerListWidth = (value: number, persist = false) => {
        const nextWidth = clampTrackerListWidth(value)
        trackerListWidthRef.current = nextWidth
        setTrackerListWidth(nextWidth)
        if (persist) {
            window.localStorage.setItem(TRACKER_LIST_WIDTH_STORAGE_KEY, String(nextWidth))
        }
    }

    const updateTrackerListWidthFromPointer = (event: ReactPointerEvent<HTMLDivElement>) => {
        if (!event.currentTarget.hasPointerCapture(event.pointerId)) return
        const bounds = splitPaneRef.current?.getBoundingClientRect()
        if (!bounds || bounds.width <= 0) return
        updateTrackerListWidth(((event.clientX - bounds.left) / bounds.width) * 100)
    }

    const finishPanelResize = (event: ReactPointerEvent<HTMLDivElement>) => {
        if (event.currentTarget.hasPointerCapture(event.pointerId)) {
            event.currentTarget.releasePointerCapture(event.pointerId)
        }
        setResizingPanels(false)
        window.localStorage.setItem(
            TRACKER_LIST_WIDTH_STORAGE_KEY,
            String(trackerListWidthRef.current),
        )
    }

    const handlePanelResizeKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
        const keyboardStep = event.shiftKey ? 5 : 2
        let nextWidth: number | null = null
        if (event.key === "ArrowLeft") nextWidth = trackerListWidthRef.current - keyboardStep
        if (event.key === "ArrowRight") nextWidth = trackerListWidthRef.current + keyboardStep
        if (event.key === "Home") nextWidth = MIN_TRACKER_LIST_WIDTH
        if (event.key === "End") nextWidth = MAX_TRACKER_LIST_WIDTH
        if (nextWidth === null) return
        event.preventDefault()
        updateTrackerListWidth(nextWidth, true)
    }

    const splitPaneStyle = {
        "--tracker-list-width": `${trackerListWidth}%`,
    } as CSSProperties

    return (
        <div className="flex h-full min-h-0 flex-col gap-3.5">
            {/* Toolbar — search on the left, primary action on the right. */}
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
                                placeholder={t("trackers.searchPlaceholder")}
                                value={search}
                                onChange={(event) => {
                                    setSearch(event.target.value)
                                    setMobileDetailOpen(false)
                                }}
                            />
                            {search ? (
                                <InputGroupAddon align="inline-end">
                                    <Button
                                        variant="ghost"
                                        size="icon"
                                        className="h-6 w-6"
                                        onClick={() => {
                                            setSearch("")
                                            setMobileDetailOpen(false)
                                        }}
                                        aria-label={t("common.clear")}
                                        title={t("common.clear")}
                                    >
                                        <X className="h-3.5 w-3.5" />
                                    </Button>
                                </InputGroupAddon>
                            ) : null}
                        </InputGroup>
                    </div>
                    {failed && <Button size="sm" variant="outline" onClick={() => {
                        setParams(prev => { prev.delete("failed"); return prev }, { replace: true })
                        setPage(1)
                    }}>{t("dashboard.failedChecks")} <X /></Button>}
                </div>
                <div className="flex items-center gap-2 self-end sm:self-center">
                    <span className="hidden text-xs text-muted-foreground sm:inline-block">
                        {t("trackers.totalCount", { count: total })}
                    </span>
                    <Button
                        type="button"
                        variant="outline"
                        size="icon"
                        className={mobileDetailOpen ? "hidden h-9 w-9 lg:inline-flex" : "h-9 w-9"}
                        disabled={isFetching}
                        aria-label={t("common.refresh")}
                        title={t("common.refresh")}
                        onClick={() => {
                            void refetch()
                            setDetailRefreshKey((value) => value + 1)
                        }}
                    >
                        <RefreshCw className={`size-4 ${isFetching ? "animate-spin" : ""}`} />
                    </Button>
                    <div className="flex items-center gap-2">
                        {mobileDetailOpen && (
                            <Button type="button" variant="outline" className="h-9 min-w-0 shrink lg:hidden" onClick={() => setMobileDetailOpen(false)}>
                                {t("trackers.backToList")}
                            </Button>
                        )}
                        <Button onClick={handleAdd} className="h-9 shadow-xs">
                            <Plus className="h-4 w-4" /> {t("trackers.addNew")}
                        </Button>
                    </div>
                </div>
            </div>

            {/* Two-pane master-detail area. On xl+ the separator resizes both panes;
                smaller screens retain the stacked layout. */}
            <div
                ref={splitPaneRef}
                inert={searchPending || isPlaceholderData}
                aria-busy={isFetching}
                className={`flex min-h-0 flex-1 flex-col gap-3.5 lg:flex-row lg:gap-0 ${resizingPanels ? "select-none" : ""}`}
                style={splitPaneStyle}
            >
                <div
                    id="tracker-list-pane"
                    className={`${mobileDetailOpen ? "hidden" : "flex"} min-h-0 w-full flex-1 flex-col gap-3 lg:flex lg:w-[var(--tracker-list-width)] lg:min-w-0 lg:flex-none lg:pr-2`}
                >
                    <TrackerList
                        trackers={trackers}
                        loading={loading}
                        selectedTrackerName={visibleSelectedTrackerName}
                        onSelect={(name) => { setSelectedTrackerName(name); setMobileDetailOpen(true) }}
                        onEdit={handleEdit}
                        onDelete={setDeleteName}
                        onCheck={handleCheck}
                        checkingName={checkTracker.isPending ? checkTracker.variables : undefined}
                    />

                    <DataPagination
                        page={page}
                        pageSize={pageSize}
                        total={total}
                        onPageChange={setPage}
                        onPageSizeChange={setPageSize}
                        onBeforeChange={() => setMobileDetailOpen(false)}
                    />
                </div>

                <div
                    role="separator"
                    aria-label={t("trackers.resizePanels")}
                    aria-orientation="vertical"
                    aria-controls="tracker-list-pane tracker-detail-pane"
                    aria-valuemin={MIN_TRACKER_LIST_WIDTH}
                    aria-valuemax={MAX_TRACKER_LIST_WIDTH}
                    aria-valuenow={Math.round(trackerListWidth)}
                    tabIndex={0}
                    className="group hidden w-4 shrink-0 touch-none cursor-col-resize items-stretch justify-center rounded-sm outline-none focus-visible:ring-2 focus-visible:ring-ring lg:flex"
                    onPointerDown={(event) => {
                        event.currentTarget.setPointerCapture(event.pointerId)
                        setResizingPanels(true)
                    }}
                    onPointerMove={updateTrackerListWidthFromPointer}
                    onPointerUp={finishPanelResize}
                    onPointerCancel={finishPanelResize}
                    onKeyDown={handlePanelResizeKeyDown}
                    onDoubleClick={() => updateTrackerListWidth(DEFAULT_TRACKER_LIST_WIDTH, true)}
                >
                    <span
                        className={`w-px transition-colors ${resizingPanels
                            ? "bg-primary"
                            : "bg-border group-hover:bg-primary/70"}`}
                        aria-hidden="true"
                    />
                </div>

                <div
                    id="tracker-detail-pane"
                    className={`${mobileDetailOpen ? "flex" : "hidden"} min-h-0 w-full min-w-0 flex-1 flex-col gap-3 overflow-y-auto lg:flex lg:pl-2`}
                >
                    <TrackerDetail
                        trackerName={visibleSelectedTrackerName}
                        liveTracker={selectedTracker}
                        refreshKey={detailRefreshKey}
                        onEdit={handleEdit}
                        onCheck={handleCheck}
                        checking={checkTracker.isPending && checkTracker.variables === visibleSelectedTrackerName}
                        onBackToList={() => setMobileDetailOpen(false)}
                    />
                </div>
            </div>

            <TrackerDialog
                open={dialogOpen}
                onOpenChange={setDialogOpen}
                trackerName={editingTracker}
                onSuccess={async (trackerName) => {
                    await queryClient.invalidateQueries({ queryKey: ["trackers"] })
                    setSelectedTrackerName(trackerName)
                }}
            />

            <AlertDialog open={!!deleteName} onOpenChange={(open) => !open && setDeleteName(null)}>
                <AlertDialogContent>
                    <AlertDialogHeader>
                        <AlertDialogTitle>{t("common.confirm")}</AlertDialogTitle>
                        <AlertDialogDescription>
                            {t("common.delete")} {deleteName}?
                        </AlertDialogDescription>
                    </AlertDialogHeader>
                    <AlertDialogFooter>
                        <AlertDialogCancel>{t("common.cancel")}</AlertDialogCancel>
                        <AlertDialogAction onClick={handleConfirmDelete}>{t("common.confirm")}</AlertDialogAction>
                    </AlertDialogFooter>
                </AlertDialogContent>
            </AlertDialog>
        </div>
    )
}
