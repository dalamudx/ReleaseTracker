import { useEffect, useState } from "react"
import { useQuery } from "@tanstack/react-query"
import { notificationTemplates } from "@/api/notification-templates"
import { useTranslation } from "react-i18next"
import { Edit, MoreHorizontal, Plus, RefreshCw, Search, Send, Trash2, X } from "lucide-react"
import { useForm, useWatch } from "react-hook-form"

import { Button } from "@/components/ui/button"
import {
    Table,
    TableBody,
    TableCell,
    TableHead,
    TableHeader,
    TableRow,
} from "@/components/ui/table"
import {
    DropdownMenu,
    DropdownMenuContent,
    DropdownMenuItem,
    DropdownMenuSeparator,
    DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
    Dialog,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogHeader,
    DialogTitle,
} from "@/components/ui/dialog"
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
import {
    Form,
    FormControl,
    FormDescription,
    FormField,
    FormItem,
    FormLabel,
    FormMessage,
} from "@/components/ui/form"
import {
    Select,
    SelectContent,
    SelectItem,
    SelectTrigger,
    SelectValue,
} from "@/components/ui/select"
import { Input } from "@/components/ui/input"
import { Switch } from "@/components/ui/switch"
import { Badge } from "@/components/ui/badge"
import { Checkbox } from "@/components/ui/checkbox"
import {
    InputGroup,
    InputGroupAddon,
    InputGroupInput,
    InputGroupText,
} from "@/components/ui/input-group"
import { DataPagination } from "@/components/common/DataPagination"
import { usePageSize } from "@/hooks/use-page-size"
import {
    useCreateNotifier,
    useDeleteNotifier,
    useNotifiers,
    useTestNotifier,
    useUpdateNotifier,
} from "@/hooks/queries"

import type { Notifier } from "@/api/types"
import { toast } from "sonner"


export function NotifierSettings() {
    const { t } = useTranslation()
    const [dialogOpen, setDialogOpen] = useState(false)
    const [editingNotifier, setEditingNotifier] = useState<Notifier | null>(null)
    const [pendingDeleteNotifierId, setPendingDeleteNotifierId] = useState<number | null>(null)
    const [search, setSearch] = useState("")
    const [page, setPage] = useState(1)
    const [pageSize, setPageSize] = usePageSize()

    const skip = (page - 1) * pageSize
    const { data, isLoading: loading, isFetching, refetch } = useNotifiers({
        skip,
        limit: pageSize,
        search: search.trim() || undefined,
    })
    const notifiers = data?.items ?? []
    const total = data?.total ?? 0

    const deleteNotifier = useDeleteNotifier()
    const testNotifier = useTestNotifier()

    const handleDelete = async () => {
        if (pendingDeleteNotifierId === null) return
        try {
            await deleteNotifier.mutateAsync(pendingDeleteNotifierId)
            toast.success(t("common.deleted"))
        } catch {
            toast.error(t("common.deleteFailed"))
        } finally {
            setPendingDeleteNotifierId(null)
        }
    }

    const handleTest = async (id: number) => {
        try {
            const ok = await testNotifier.mutateAsync(id)
            toast.success(
                ok
                    ? t("settings.notifications.dialog.testSuccess")
                    : t("settings.notifications.dialog.testFailed"),
            )
        } catch (error: unknown) {
            const detail = (error as { response?: { data?: { detail?: string } } })?.response?.data?.detail
            toast.error(detail || t("settings.notifications.dialog.testFailed"))
        }
    }

    return (
        <div className="flex min-h-0 flex-1 flex-col gap-4">
            {/* Toolbar — search + primary action. */}
            {/* Toolbar — 搜索 + 统计与操作 */}
            <div className="flex flex-none flex-col gap-2.5 rounded-lg border border-border/60 bg-card/60 p-3 shadow-xs sm:flex-row sm:flex-wrap sm:items-center sm:justify-between">
                <div className="flex flex-1 flex-wrap items-center gap-2">
                    {/* 搜索框 */}
                    <div className="w-full min-w-[14rem] sm:w-64">
                        <InputGroup>
                            <InputGroupAddon align="inline-start">
                                <InputGroupText>
                                    <Search className="h-4 w-4" />
                                </InputGroupText>
                            </InputGroupAddon>
                            <InputGroupInput
                                placeholder={t("settings.notifications.searchPlaceholder")}
                                value={search}
                                onChange={(event) => {
                                    setSearch(event.target.value)
                                    setPage(1)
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
                                            setPage(1)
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
                </div>
                <div className="flex items-center gap-2 self-end sm:self-center">
                    <span className="hidden text-xs text-muted-foreground sm:inline-block">
                        {t("settings.notifications.totalCount", { count: total })}
                    </span>
                    <Button
                        variant="outline"
                        size="icon"
                        className="h-9 w-9"
                        disabled={isFetching}
                        aria-label={t("common.refresh")}
                        title={t("common.refresh")}
                        onClick={() => void refetch()}
                    >
                        <RefreshCw className={`size-4 ${isFetching ? "animate-spin" : ""}`} />
                    </Button>
                    <Button
                        onClick={() => {
                            setEditingNotifier(null)
                            setDialogOpen(true)
                        }}
                        className="h-9 shadow-xs"
                    >
                        <Plus className="h-4 w-4" />
                        {t("settings.notifications.add")}
                    </Button>
                </div>
            </div>

            <div className="flex min-h-0 flex-1 flex-col gap-3">
                <div className="min-h-0 flex-1 overflow-auto rounded-md border">
                    <Table className="table-fixed md:table-auto" containerClassName="overflow-visible">
                        <TableHeader className="sticky top-0 z-10 bg-background">
                            <TableRow>
                                <TableHead className="md:w-[40%] lg:w-[26%] lg:min-w-[12rem]">
                                    {t("settings.notifications.table.name")}
                                </TableHead>
                                <TableHead className="hidden w-[28%] lg:table-cell">
                                    {t("settings.notifications.table.url")}
                                </TableHead>
                                <TableHead className="hidden md:table-cell">
                                    {t("settings.notifications.table.events")}
                                </TableHead>
                                <TableHead className="w-20 md:w-auto">{t("settings.notifications.table.status")}</TableHead>
                                <TableHead className="w-18 text-right md:w-[1%]">
                                    {t("settings.notifications.table.actions")}
                                </TableHead>
                            </TableRow>
                        </TableHeader>
                        <TableBody>
                            {loading ? (
                                <TableRow>
                                    <TableCell colSpan={5} className="h-24 text-center text-sm text-muted-foreground">
                                        {t("common.loading")}
                                    </TableCell>
                                </TableRow>
                            ) : notifiers.length === 0 ? (
                                <TableRow>
                                    <TableCell colSpan={5} className="h-24 text-center text-sm text-muted-foreground">
                                        {t("common.noData")}
                                    </TableCell>
                                </TableRow>
                            ) : (
                                notifiers.map((notifier) => (
                                    <TableRow key={notifier.id} className="transition-colors hover:bg-muted/40">
                                        <TableCell className="max-w-0 py-3 align-middle font-medium">
                                            <div className="min-w-0 space-y-0.5">
                                                <div className="flex flex-wrap items-center gap-2">
                                                    <span className="min-w-0 max-w-full break-all whitespace-normal md:truncate">{notifier.name}</span>
                                                    <Badge variant="outline" className="h-5 shrink-0 text-[10px]">
                                                        {t(`settings.notifications.types.${notifier.type}`, {
                                                            defaultValue: notifier.type,
                                                        })}
                                                    </Badge>
                                                </div>
                                                <code className="block truncate font-mono text-xs font-normal text-muted-foreground lg:hidden" title={notifier.url}>
                                                    {notifier.url}
                                                </code>
                                                {notifier.description ? (
                                                    <div
                                                        className="line-clamp-1 text-xs font-normal text-muted-foreground"
                                                        title={notifier.description}
                                                    >
                                                        {notifier.description}
                                                    </div>
                                                ) : null}
                                            </div>
                                        </TableCell>
                                        <TableCell className="hidden max-w-0 py-3 align-middle lg:table-cell">
                                            <code
                                                className="block w-fit max-w-full truncate rounded bg-muted/40 px-1.5 py-0.5 font-mono text-xs text-foreground/80"
                                                title={notifier.url}
                                            >
                                                {notifier.url}
                                            </code>
                                        </TableCell>
                                        <TableCell className="hidden py-3 align-middle md:table-cell">
                                            <div className="flex flex-wrap gap-1">
                                                {notifier.events.map((eventKey) => (
                                                    <Badge
                                                        key={eventKey}
                                                        variant="outline"
                                                        className="border-border/60 bg-muted/30 text-[10px]"
                                                    >
                                                        {t(`settings.notifications.eventTypes.${eventKey}`, {
                                                            defaultValue: eventKey,
                                                        })}
                                                    </Badge>
                                                ))}
                                            </div>
                                        </TableCell>
                                        <TableCell className="py-3 align-middle">
                                            <Badge
                                                variant={notifier.enabled ? "secondary" : "outline"}
                                                className="h-5 text-[10px]"
                                            >
                                                {notifier.enabled
                                                    ? t("settings.notifications.table.enabled")
                                                    : t("settings.notifications.table.disabled")}
                                            </Badge>
                                        </TableCell>
                                        <TableCell className="w-[1%] whitespace-nowrap py-3 text-right align-middle">
                                            <DropdownMenu>
                                                <DropdownMenuTrigger asChild>
                                                    <Button variant="ghost" size="icon" className="h-7 w-7">
                                                        <MoreHorizontal className="h-3.5 w-3.5" />
                                                        <span className="sr-only">{t("common.actions")}</span>
                                                    </Button>
                                                </DropdownMenuTrigger>
                                                <DropdownMenuContent align="end">
                                                    <DropdownMenuItem
                                                        onClick={() => {
                                                            setEditingNotifier(notifier)
                                                            setDialogOpen(true)
                                                        }}
                                                    >
                                                        <Edit className="h-4 w-4" />
                                                        {t("common.edit")}
                                                    </DropdownMenuItem>
                                                    <DropdownMenuItem onClick={() => handleTest(notifier.id)}>
                                                        <Send className="h-4 w-4" />
                                                        {t("settings.notifications.dialog.test")}
                                                    </DropdownMenuItem>
                                                    <DropdownMenuSeparator />
                                                    <DropdownMenuItem
                                                        className="text-destructive focus:text-destructive"
                                                        onClick={() => setPendingDeleteNotifierId(notifier.id)}
                                                    >
                                                        <Trash2 className="h-4 w-4" />
                                                        {t("common.delete")}
                                                    </DropdownMenuItem>
                                                </DropdownMenuContent>
                                            </DropdownMenu>
                                        </TableCell>
                                    </TableRow>
                                ))
                            )}
                        </TableBody>
                    </Table>
                </div>

                <DataPagination
                    page={page}
                    pageSize={pageSize}
                    total={total}
                    onPageChange={setPage}
                    onPageSizeChange={setPageSize}
                />
            </div>

            <NotifierDialog
                open={dialogOpen}
                onOpenChange={setDialogOpen}
                notifier={editingNotifier}
            />

            <AlertDialog
                open={pendingDeleteNotifierId !== null}
                onOpenChange={(open) => {
                    if (!open) setPendingDeleteNotifierId(null)
                }}
            >
                <AlertDialogContent>
                    <AlertDialogHeader>
                        <AlertDialogTitle>{t("common.confirm")}</AlertDialogTitle>
                        <AlertDialogDescription>
                            {t("settings.notifications.dialog.deleteConfirm")}
                        </AlertDialogDescription>
                    </AlertDialogHeader>
                    <AlertDialogFooter>
                        <AlertDialogCancel>{t("common.cancel")}</AlertDialogCancel>
                        <AlertDialogAction onClick={handleDelete}>
                            {t("common.delete")}
                        </AlertDialogAction>
                    </AlertDialogFooter>
                </AlertDialogContent>
            </AlertDialog>
        </div>
    )
}

interface NotifierDialogProps {
    open: boolean
    onOpenChange: (open: boolean) => void
    notifier: Notifier | null
}

function NotifierDialog({ open, onOpenChange, notifier }: NotifierDialogProps) {
    const { t } = useTranslation()
    const templates = useQuery({ queryKey: ['notification-templates'], queryFn: notificationTemplates.list, enabled: open })
    const createNotifier = useCreateNotifier()
    const updateNotifier = useUpdateNotifier()

    const form = useForm<Partial<Notifier>>({
        defaultValues: {
            name: "",
            type: "webhook",
            url: "",
            events: ["new_release"],
            enabled: true,
            language: "en",
            description: "",
        },
    })
    const notifierType = useWatch({ control: form.control, name: "type" })

    useEffect(() => {
        if (open) {
            form.reset(
                notifier || {
                    name: "",
                    type: "webhook",
                    url: "",
                    events: ["new_release"],
                    enabled: true,
                    language: "en",
                    description: "",
                },
            )
        }
    }, [open, notifier, form])

    const onSubmit = async (data: Partial<Notifier>) => {
        try {
            const payload = {
                ...data,
                type: data.type || "webhook",
                language: data.language || "en",
                description: data.description || "",
            }

            if (notifier) {
                await updateNotifier.mutateAsync({ id: notifier.id, data: payload })
                toast.success(t("settings.notifications.dialog.updateSuccess"))
            } else {
                await createNotifier.mutateAsync(payload)
                toast.success(t("settings.notifications.dialog.createSuccess"))
            }
            onOpenChange(false)
        } catch (error: unknown) {
            const detail = (error as { response?: { data?: { detail?: string } } })?.response?.data?.detail
            toast.error(detail || t("common.unexpectedError"))
        }
    }

    const availableEvents = [
        { id: "new_release", label: t("settings.notifications.eventTypes.new_release") },
        { id: "republish", label: t("settings.notifications.eventTypes.republish") },
        { id: "executor_run_success", label: t("settings.notifications.eventTypes.executor_run_success") },
        { id: "executor_run_failed", label: t("settings.notifications.eventTypes.executor_run_failed") },
        { id: "executor_run_skipped", label: t("settings.notifications.eventTypes.executor_run_skipped") },
        { id: "executor_health_check_result", label: t("settings.notifications.eventTypes.executor_health_check_result") },
        { id: "executor_approval_required", label: t("settings.notifications.eventTypes.executor_approval_required") },
        { id: "executor_deployment_blocked", label: t("settings.notifications.eventTypes.executor_deployment_blocked") },
        { id: "error", label: t("settings.notifications.eventTypes.error") },
        { id: "test", label: t("settings.notifications.eventTypes.test") },
    ]

    return (
        <Dialog open={open} onOpenChange={onOpenChange}>
            <DialogContent className="sm:max-w-[525px]">
                <DialogHeader>
                    <DialogTitle>
                        {notifier
                            ? t("settings.notifications.dialog.editTitle")
                            : t("settings.notifications.dialog.addTitle")}
                    </DialogTitle>
                    <DialogDescription>
                        {t("settings.notifications.dialog.description")}
                    </DialogDescription>
                </DialogHeader>

                <Form {...form}>
                    <form onSubmit={form.handleSubmit(onSubmit)} className="space-y-4">
                        <FormField
                            control={form.control}
                            name="name"
                            render={({ field }) => (
                                <FormItem>
                                    <FormLabel>{t("settings.notifications.dialog.name")}</FormLabel>
                                    <FormControl>
                                        <Input
                                            placeholder={t("settings.notifications.dialog.placeholder.name")}
                                            {...field}
                                        />
                                    </FormControl>
                                    <FormMessage />
                                </FormItem>
                            )}
                        />
                        <FormField
                            control={form.control}
                            name="type"
                            render={({ field }) => (
                                <FormItem>
                                    <FormLabel>{t("settings.notifications.dialog.type")}</FormLabel>
                                    <Select onValueChange={field.onChange} value={field.value || "webhook"}>
                                        <FormControl>
                                            <SelectTrigger>
                                                <SelectValue />
                                            </SelectTrigger>
                                        </FormControl>
                                        <SelectContent>
                                            <SelectItem value="webhook">
                                                {t("settings.notifications.types.webhook")}
                                            </SelectItem>
                                            <SelectItem value="wecom">
                                                {t("settings.notifications.types.wecom")}
                                            </SelectItem>
                                            <SelectItem value="feishu">
                                                {t("settings.notifications.types.feishu")}
                                            </SelectItem>
                                            <SelectItem value="dingtalk">
                                                {t("settings.notifications.types.dingtalk")}
                                            </SelectItem>
                                            <SelectItem value="discord">
                                                {t("settings.notifications.types.discord")}
                                            </SelectItem>
                                            <SelectItem value="slack">
                                                {t("settings.notifications.types.slack")}
                                            </SelectItem>
                                            <SelectItem value="telegram">
                                                {t("settings.notifications.types.telegram")}
                                            </SelectItem>
                                        </SelectContent>
                                    </Select>
                                    <FormDescription>
                                        {t("settings.notifications.dialog.typeDesc")}
                                    </FormDescription>
                                    <FormMessage />
                                </FormItem>
                            )}
                        />
                        <FormField
                            control={form.control}
                            name="url"
                            render={({ field }) => (
                                <FormItem>
                                    <FormLabel>{t("settings.notifications.dialog.url")}</FormLabel>
                                    <FormControl>
                                        <Input
                                            placeholder={
                                                notifierType === "telegram"
                                                    ? "https://api.telegram.org/bot<token>/sendMessage?chat_id=<chat_id>"
                                                    : t("settings.notifications.dialog.placeholder.url")
                                            }
                                            {...field}
                                        />
                                    </FormControl>
                                    <FormMessage />
                                </FormItem>
                            )}
                        />
                        <FormField
                            control={form.control}
                            name="description"
                            render={({ field }) => (
                                <FormItem>
                                    <FormLabel>{t("common.description")}</FormLabel>
                                    <FormControl>
                                        <Input {...field} />
                                    </FormControl>
                                    <FormMessage />
                                </FormItem>
                            )}
                        />
                        <FormField
                            control={form.control}
                            name="template_id"
                            render={({ field }) => (
                                <FormItem>
                                    <FormLabel>{t('notificationTemplates.select')}</FormLabel>
                                    <Select value={String(field.value ?? 'builtin')} onValueChange={value => field.onChange(value === 'builtin' ? null : Number(value))}>
                                        <FormControl><SelectTrigger><SelectValue /></SelectTrigger></FormControl>
                                        <SelectContent>
                                            <SelectItem value="builtin">{t('notificationTemplates.builtin')}</SelectItem>
                                            {templates.data?.items.map(item => <SelectItem key={item.id} value={String(item.id)}>{item.name}</SelectItem>)}
                                        </SelectContent>
                                    </Select>
                                    {templates.isError && <p className="text-sm text-destructive">{t('notificationTemplates.loadFailed')}</p>}
                                </FormItem>
                            )}
                        />
                        <FormField
                            control={form.control}
                            name="language"
                            render={({ field }) => (
                                <FormItem>
                                    <FormLabel>{t("settings.notifications.dialog.language")}</FormLabel>
                                    <Select onValueChange={field.onChange} value={field.value || "en"}>
                                        <FormControl>
                                            <SelectTrigger>
                                                <SelectValue />
                                            </SelectTrigger>
                                        </FormControl>
                                        <SelectContent>
                                            <SelectItem value="en">
                                                {t("settings.notifications.dialog.languages.en")}
                                            </SelectItem>
                                            <SelectItem value="zh">
                                                {t("settings.notifications.dialog.languages.zh")}
                                            </SelectItem>
                                        </SelectContent>
                                    </Select>
                                    <FormDescription>
                                        {t("settings.notifications.dialog.languageDesc")}
                                    </FormDescription>
                                    <FormMessage />
                                </FormItem>
                            )}
                        />

                        <FormField
                            control={form.control}
                            name="events"
                            render={() => (
                                <FormItem>
                                    <div className="mb-4">
                                        <FormLabel className="text-base">
                                            {t("settings.notifications.dialog.events")}
                                        </FormLabel>
                                        <FormDescription>
                                            {t("settings.notifications.dialog.eventsDesc")}
                                        </FormDescription>
                                    </div>
                                    <div className="flex flex-row flex-wrap gap-4">
                                        {availableEvents.map((item) => (
                                            <FormField
                                                key={item.id}
                                                control={form.control}
                                                name="events"
                                                render={({ field }) => (
                                                    <FormItem className="flex flex-row items-start space-x-3 space-y-0">
                                                        <FormControl>
                                                            <Checkbox
                                                                checked={field.value?.includes(item.id)}
                                                                onCheckedChange={(checked) =>
                                                                    checked
                                                                        ? field.onChange([...(field.value || []), item.id])
                                                                        : field.onChange(
                                                                            field.value?.filter(
                                                                                (value: string) => value !== item.id,
                                                                            ),
                                                                        )
                                                                }
                                                            />
                                                        </FormControl>
                                                        <FormLabel className="cursor-pointer font-normal">
                                                            {item.label}
                                                        </FormLabel>
                                                    </FormItem>
                                                )}
                                            />
                                        ))}
                                    </div>
                                    <FormMessage />
                                </FormItem>
                            )}
                        />

                        <DialogFooter className="gap-4 sm:justify-end">
                            <FormField
                                control={form.control}
                                name="enabled"
                                render={({ field }) => (
                                    <FormItem className="flex flex-row items-center space-x-2 space-y-0">
                                        <FormControl>
                                            <Switch
                                                checked={field.value}
                                                onCheckedChange={field.onChange}
                                            />
                                        </FormControl>
                                        <FormLabel className="cursor-pointer text-sm font-normal text-muted-foreground">
                                            {t("common.enabled")}
                                        </FormLabel>
                                    </FormItem>
                                )}
                            />
                            <Button type="submit">{t("common.save")}</Button>
                        </DialogFooter>
                    </form>
                </Form>
            </DialogContent>
        </Dialog>
    )
}
