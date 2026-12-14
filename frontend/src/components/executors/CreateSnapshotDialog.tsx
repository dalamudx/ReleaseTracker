import { useState } from "react"
import { Camera } from "lucide-react"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"

import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog"
import { Label } from "@/components/ui/label"
import { Spinner } from "@/components/ui/spinner"
import { Textarea } from "@/components/ui/textarea"
import { useCreateExecutorSnapshot } from "@/hooks/queries"
import { getApiErrorDetailMessage } from "./executorSheetHelpers"

const NOTE_LIMIT = 256

export function CreateSnapshotDialog({ executorId, name, onCreated }: { executorId: number; name: string; onCreated: () => void }) {
    const { t } = useTranslation()
    const [open, setOpen] = useState(false)
    const [note, setNote] = useState("")
    const create = useCreateExecutorSnapshot()
    const length = Array.from(note).length
    const tooLong = length > NOTE_LIMIT

    function changeOpen(next: boolean) {
        if (create.isPending) return
        create.reset()
        setNote("")
        setOpen(next)
    }

    return (
        <Dialog open={open} onOpenChange={changeOpen}>
            <DialogTrigger asChild>
                <Button size="sm"><Camera data-icon="inline-start" />{t("executors.snapshots.actions.create")}</Button>
            </DialogTrigger>
            <DialogContent showCloseButton={!create.isPending} className="max-h-[90dvh] grid-cols-1 overflow-y-auto">
                <DialogHeader>
                    <DialogTitle>{t("executors.snapshots.actions.create")}</DialogTitle>
                    <DialogDescription className="[overflow-wrap:anywhere]">{t("executors.snapshots.createDescription", { name })}</DialogDescription>
                </DialogHeader>
                <form className="flex flex-col gap-4" onSubmit={event => {
                    event.preventDefault()
                    if (tooLong || create.isPending) return
                    create.mutate({ executorId, note }, { onSuccess: () => {
                        toast.success(t("executors.snapshots.toasts.created"))
                        setOpen(false)
                        onCreated()
                    } })
                }}>
                    <div className="flex flex-col gap-2" data-invalid={tooLong}>
                        <Label htmlFor="snapshot-note">{t("executors.snapshots.note")}</Label>
                        <Textarea id="snapshot-note" value={note} onChange={event => setNote(event.target.value)}
                            disabled={create.isPending} aria-invalid={tooLong} aria-describedby="snapshot-note-limit" />
                        <p id="snapshot-note-limit" className="flex justify-between gap-2 text-xs text-muted-foreground">
                            <span>{t("executors.snapshots.noteHint")}</span>
                            <span className={tooLong ? "text-destructive" : undefined}>{length}/{NOTE_LIMIT}</span>
                        </p>
                    </div>
                    {tooLong && <p role="alert" className="text-sm text-destructive">{t("executors.snapshots.noteTooLong", { limit: NOTE_LIMIT })}</p>}
                    {create.isError && <p role="alert" className="text-sm text-destructive [overflow-wrap:anywhere]">
                        {getApiErrorDetailMessage(create.error) || t("executors.snapshots.toasts.createFailed")}
                    </p>}
                    <DialogFooter>
                        <Button type="button" variant="outline" disabled={create.isPending} onClick={() => changeOpen(false)}>{t("common.cancel")}</Button>
                        <Button type="submit" disabled={create.isPending || tooLong}>
                            {create.isPending && <Spinner data-icon="inline-start" />}
                            {t("executors.snapshots.actions.create")}
                        </Button>
                    </DialogFooter>
                </form>
            </DialogContent>
        </Dialog>
    )
}
