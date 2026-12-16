import { useState } from "react"
import { Plus, RefreshCw, Search, X } from "lucide-react"
import { useTranslation } from "react-i18next"

import type { DeploymentEnvironment } from "@/api/types"
import { DeploymentEnvironmentDialog } from "@/components/deployment-environments/DeploymentEnvironmentDialog"

import { DeploymentEnvironmentList } from "@/components/deployment-environments/DeploymentEnvironmentList"
import { Button } from "@/components/ui/button"
import {
    InputGroup,
    InputGroupAddon,
    InputGroupInput,
    InputGroupText,
} from "@/components/ui/input-group"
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
import { usePagedSearch } from "@/hooks/use-paged-search"
import {
    useDeleteDeploymentEnvironment,
    useDeploymentEnvironments,
} from "@/hooks/queries"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"

export default function DeploymentEnvironmentsPage() {
    const { t } = useTranslation()
    const queryClient = useQueryClient()
    const [dialogOpen, setDialogOpen] = useState(false)
    const [editingDeploymentEnvironment, setEditingDeploymentEnvironment] = useState<DeploymentEnvironment | null>(null)
    const [deleteId, setDeleteId] = useState<number | null>(null)
    const { page, setPage, search, setSearch, debouncedSearch, searchPending } = usePagedSearch()
    const [pageSize, setPageSize] = usePageSize()

    const skip = (page - 1) * pageSize
    const { data, isLoading: loading, isError, isFetching, isPlaceholderData, refetch } = useDeploymentEnvironments({
        skip,
        limit: pageSize,
        search: debouncedSearch || undefined,
    })
    const deploymentEnvironments = data?.items ?? []
    const total = data?.total ?? 0

    const deleteDeploymentEnvironment = useDeleteDeploymentEnvironment()

    const handleAdd = () => {
        setEditingDeploymentEnvironment(null)
        setDialogOpen(true)
    }

    const handleEdit = (deploymentEnvironment: DeploymentEnvironment) => {
        setEditingDeploymentEnvironment(deploymentEnvironment)
        setDialogOpen(true)
    }

    const handleConfirmDelete = async () => {
        if (deleteId === null) return
        try {
            await deleteDeploymentEnvironment.mutateAsync(deleteId)
            toast.success(t("common.deleted"))
        } catch (error) {
            console.error("Failed to delete deployment environment", error)
            toast.error(t("common.deleteFailed"))
        } finally {
            setDeleteId(null)
        }
    }

    return (
        <div className="flex h-full min-h-0 flex-col gap-4">
            {/* Toolbar — 搜索 + 统计与操作 */}
            <div className="flex flex-none flex-col gap-2.5 rounded-lg border border-border/60 bg-card/60 p-3 shadow-xs sm:flex-row sm:flex-wrap sm:items-center sm:justify-between">
                <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
                    {/* 搜索框 */}
                    <div className="w-full sm:max-w-80">
                        <InputGroup>
                            <InputGroupAddon align="inline-start">
                                <InputGroupText>
                                    <Search className="h-4 w-4" />
                                </InputGroupText>
                            </InputGroupAddon>
                            <InputGroupInput
                                placeholder={t("deploymentEnvironments.searchPlaceholder")}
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
                        {t("deploymentEnvironments.totalCount", { count: total })}
                    </span>
                    <Button
                        variant="outline"
                        size="icon"
                        className="h-9 w-9"
                        onClick={() => void refetch()}
                        disabled={isFetching}
                        title={t("common.refresh")}
                    >
                        <RefreshCw className={`h-3.5 w-3.5 ${isFetching ? "animate-spin" : ""}`} />
                        <span className="sr-only">{t("common.refresh")}</span>
                    </Button>
                    <Button onClick={handleAdd} className="h-9 shadow-xs">
                        <Plus className="h-4 w-4" /> {t("deploymentEnvironments.addNew")}
                    </Button>
                </div>
            </div>

            <div inert={searchPending || isPlaceholderData} aria-busy={isFetching} className="flex min-h-0 flex-1 flex-col gap-3">
                {isError ? (
                    <QueryErrorState onRetry={() => void refetch()} />
                ) : (
                    <>
                <DeploymentEnvironmentList
                    deploymentEnvironments={deploymentEnvironments}
                    loading={loading}
                    onEdit={handleEdit}
                    onDelete={setDeleteId}
                />

                <DataPagination
                    page={page}
                    pageSize={pageSize}
                    total={total}
                    onPageChange={setPage}
                    onPageSizeChange={setPageSize}
                />
                    </>
                )}
            </div>

            <DeploymentEnvironmentDialog
                open={dialogOpen}
                onOpenChange={setDialogOpen}
                deploymentEnvironment={editingDeploymentEnvironment}
                onSuccess={() => queryClient.invalidateQueries({ queryKey: ["deployment-environments"] })}
            />

            <AlertDialog open={deleteId !== null} onOpenChange={(open) => !open && setDeleteId(null)}>
                <AlertDialogContent>
                    <AlertDialogHeader>
                        <AlertDialogTitle>{t("common.confirm")}</AlertDialogTitle>
                        <AlertDialogDescription>
                            {t("deploymentEnvironments.deleteConfirm")}
                        </AlertDialogDescription>
                    </AlertDialogHeader>
                    <AlertDialogFooter>
                        <AlertDialogCancel>{t("common.cancel")}</AlertDialogCancel>
                        <AlertDialogAction onClick={handleConfirmDelete}>
                            {t("common.confirm")}
                        </AlertDialogAction>
                    </AlertDialogFooter>
                </AlertDialogContent>
            </AlertDialog>
        </div>
    )
}
