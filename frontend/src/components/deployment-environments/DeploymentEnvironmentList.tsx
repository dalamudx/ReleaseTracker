import { ListSkeleton } from "@/components/common/ListSkeleton"
import { CircleCheck, CircleSlash, Edit, MoreHorizontal, Trash2 } from "lucide-react"
import { useTranslation } from "react-i18next"

import type { DeploymentEnvironment } from "@/api/types"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
    DropdownMenu,
    DropdownMenuContent,
    DropdownMenuItem,
    DropdownMenuSeparator,
    DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
    Table,
    TableBody,
    TableCell,
    TableHead,
    TableHeader,
    TableRow,
} from "@/components/ui/table"
import { cn } from "@/lib/utils"
import { buildConnectionSummary } from "./deploymentEnvironmentHelpers"

interface DeploymentEnvironmentListProps {
    deploymentEnvironments: DeploymentEnvironment[]
    loading: boolean
    onEdit: (deploymentEnvironment: DeploymentEnvironment) => void
    onDelete: (id: number) => void
}

export function DeploymentEnvironmentList({
    deploymentEnvironments,
    loading,
    onEdit,
    onDelete,
}: DeploymentEnvironmentListProps) {
    const { t } = useTranslation()

    return (
        <div className="min-h-0 overflow-auto rounded-md border sm:flex-1">
            <Table className="table-fixed md:table-auto" containerClassName="overflow-visible">
                <TableHeader className="sticky top-0 z-10 bg-background">
                    <TableRow>
                        <TableHead className="md:min-w-[12rem]">{t("deploymentEnvironments.table.name")}</TableHead>
                        <TableHead className="hidden md:table-cell">{t("deploymentEnvironments.table.type")}</TableHead>
                        <TableHead className="hidden min-w-[16rem] md:table-cell">{t("deploymentEnvironments.table.endpoint")}</TableHead>
                        <TableHead className="hidden md:table-cell">
                            {t("deploymentEnvironments.table.secrets")}
                        </TableHead>
                        <TableHead className="hidden md:table-cell">{t("deploymentEnvironments.table.status")}</TableHead>
                        <TableHead className="w-20 text-right md:w-[1%]">
                            {t("deploymentEnvironments.table.actions")}
                        </TableHead>
                    </TableRow>
                </TableHeader>
                <TableBody>
                    {loading ? (
                        <TableRow>
                            <TableCell colSpan={6} className="p-0">
                                <ListSkeleton />
                            </TableCell>
                        </TableRow>
                    ) : deploymentEnvironments.length === 0 ? (
                        <TableRow>
                            <TableCell colSpan={6} className="h-24 text-center text-sm text-muted-foreground">
                                {t("common.noData")}
                            </TableCell>
                        </TableRow>
                    ) : (
                        deploymentEnvironments.map((deploymentEnvironment) => {
                            const connectionSummary = buildConnectionSummary(deploymentEnvironment)
                            const credentialName = deploymentEnvironment.credential_name

                            return (
                                <TableRow
                                    key={deploymentEnvironment.id}
                                    className="transition-colors hover:bg-muted/40"
                                >
                                    <TableCell className="py-3 align-middle">
                                        <div className="min-w-0 space-y-1">
                                            <div
                                                className="truncate font-medium text-foreground"
                                                title={deploymentEnvironment.name}
                                            >
                                                {deploymentEnvironment.name}
                                            </div>
                                            {deploymentEnvironment.description ? (
                                                <div
                                                    className="line-clamp-1 text-xs text-muted-foreground"
                                                    title={deploymentEnvironment.description}
                                                >
                                                    {deploymentEnvironment.description}
                                                </div>
                                            ) : null}
                                            <div className="flex min-w-0 flex-wrap items-center gap-1.5 md:hidden">
                                                <Badge variant="outline" className="h-4 px-1.5 text-[9px] font-medium uppercase">
                                                    {deploymentEnvironment.type}
                                                </Badge>
                                                <span className={cn("text-[10px]", deploymentEnvironment.enabled ? "text-success" : "text-muted-foreground")}>
                                                    {deploymentEnvironment.enabled ? t("common.enabled") : t("common.disabled")}
                                                </span>
                                                <span className="max-w-full truncate font-mono text-[10px] text-muted-foreground" title={connectionSummary.primary}>
                                                    {`${t("deploymentEnvironments.table.endpoint")}: ${connectionSummary.primary}`}
                                                </span>
                                            </div>
                                        </div>
                                    </TableCell>

                                    {/* Type — uppercase badge. */}
                                    <TableCell className="hidden py-3 align-middle md:table-cell">
                                        <Badge
                                            variant="outline"
                                            className="border-border/60 bg-muted/30 px-1.5 text-[10px] font-medium uppercase"
                                        >
                                            {deploymentEnvironment.type}
                                        </Badge>
                                    </TableCell>

                                    {/* Endpoint summary. */}
                                    <TableCell className="hidden py-3 align-middle md:table-cell">
                                        <div className="min-w-0 space-y-0.5">
                                            <div
                                                className="truncate text-sm text-foreground"
                                                title={connectionSummary.primary}
                                            >
                                                {connectionSummary.primary}
                                            </div>
                                            {connectionSummary.secondary ? (
                                                <div
                                                    className="truncate text-xs text-muted-foreground"
                                                    title={connectionSummary.secondary}
                                                >
                                                    {connectionSummary.secondary}
                                                </div>
                                            ) : null}
                                        </div>
                                    </TableCell>

                                    {/* Credential reference. */}
                                    <TableCell className="hidden py-3 align-middle md:table-cell">
                                        {credentialName ? (
                                            <Badge
                                                variant="secondary"
                                                className="gap-1 px-1.5 font-normal"
                                            >
                                                <span className="text-[10px] uppercase tracking-wide text-muted-foreground">
                                                    credential
                                                </span>
                                                <span className="max-w-[12rem] truncate font-mono text-xs text-foreground/90">
                                                    {credentialName}
                                                </span>
                                            </Badge>
                                        ) : (
                                            <span className="text-xs text-muted-foreground">—</span>
                                        )}
                                    </TableCell>

                                    {/* Enabled state. */}
                                    <TableCell className="hidden py-3 align-middle md:table-cell">
                                        <div
                                            className={cn(
                                                "flex items-center gap-1.5 text-xs",
                                                deploymentEnvironment.enabled
                                                    ? "text-foreground"
                                                    : "text-muted-foreground",
                                            )}
                                        >
                                            {deploymentEnvironment.enabled ? (
                                                <CircleCheck className="h-4 w-4 text-primary" />
                                            ) : (
                                                <CircleSlash className="h-4 w-4 text-muted-foreground/60" />
                                            )}
                                            <span>
                                                {deploymentEnvironment.enabled
                                                    ? t("common.enabled")
                                                    : t("common.disabled")}
                                            </span>
                                        </div>
                                    </TableCell>

                                    {/* Actions. */}
                                    <TableCell className="w-[1%] whitespace-nowrap py-3 text-right align-middle">
                                        <DropdownMenu>
                                            <DropdownMenuTrigger asChild>
                                                <Button variant="ghost" size="icon" className="h-7 w-7">
                                                    <MoreHorizontal className="h-3.5 w-3.5" />
                                                    <span className="sr-only">{t("common.actions")}</span>
                                                </Button>
                                            </DropdownMenuTrigger>
                                            <DropdownMenuContent align="end">
                                                <DropdownMenuItem onClick={() => onEdit(deploymentEnvironment)}>
                                                    <Edit className="h-4 w-4" />
                                                    {t("common.edit")}
                                                </DropdownMenuItem>
                                                <DropdownMenuSeparator />
                                                <DropdownMenuItem
                                                    className="text-destructive focus:text-destructive"
                                                    onClick={() => onDelete(deploymentEnvironment.id)}
                                                >
                                                    <Trash2 className="h-4 w-4" />
                                                    {t("common.delete")}
                                                </DropdownMenuItem>
                                            </DropdownMenuContent>
                                        </DropdownMenu>
                                    </TableCell>
                                </TableRow>
                            )
                        })
                    )}
                </TableBody>
            </Table>
        </div>
    )
}
