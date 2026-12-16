import { useEffect, useRef, useState } from "react"
import { isAxiosError } from "axios"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"
import type { ProfileChange, User } from "@/api/types"
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { useAuth } from "@/context/auth-context"

const size = 128
const centered = { x: 0, y: 0, zoom: 1 }

async function readAvatar(file: File) {
    if (file.size > 2 * 1024 * 1024) throw new Error("Image too large")
    const header = String.fromCharCode(...new Uint8Array(await file.slice(0, 12).arrayBuffer()))
    if (!header.startsWith("\x89PNG\r\n\x1a\n") && !header.startsWith("\xff\xd8\xff") &&
        !(header.startsWith("RIFF") && header.endsWith("WEBP"))) throw new Error("Unsupported image")
    return createImageBitmap(file)
}

export function AccountForm({ user, onClose }: { user: User; onClose: () => void }) {
    const { t } = useTranslation()
    const { updateProfile } = useAuth()
    const [email, setEmail] = useState(user.email ?? "")
    const [photo, setPhoto] = useState<ImageBitmap | null>(null)
    const [removed, setRemoved] = useState(false)
    const [busy, setBusy] = useState(false)
    const [crop, setCrop] = useState(centered)
    const file = useRef<HTMLInputElement>(null)
    const canvas = useRef<HTMLCanvasElement>(null)
    const drag = useRef<{ x: number; y: number } | null>(null)
    const emailChanged = email.trim() !== (user.email ?? "")
    const changed = emailChanged || photo || removed

    useEffect(() => () => photo?.close(), [photo])
    useEffect(() => {
        const ctx = canvas.current?.getContext("2d")
        if (!ctx || !photo) return
        const scale = size * crop.zoom / Math.min(photo.width, photo.height)
        const w = photo.width * scale, h = photo.height * scale
        ctx.clearRect(0, 0, size, size)
        ctx.imageSmoothingQuality = "high"
        ctx.drawImage(photo, (size - w) / 2 + crop.x, (size - h) / 2 + crop.y, w, h)
    }, [photo, crop])

    function move(dx: number, dy: number, zoom = crop.zoom) {
        if (!photo) return
        const scale = size * zoom / Math.min(photo.width, photo.height)
        const clamp = (value: number, length: number) => {
            const limit = (length * scale - size) / 2
            return Math.max(-limit, Math.min(limit, value))
        }
        setCrop(prev => ({ x: clamp(prev.x + dx, photo.width), y: clamp(prev.y + dy, photo.height), zoom }))
    }

    async function selectPhoto(input: HTMLInputElement) {
        const selected = input.files?.[0]
        input.value = ""
        if (!selected) return
        setBusy(true)
        try {
            const image = await readAvatar(selected)
            if (!input.isConnected) return image.close()
            setPhoto(image)
            setCrop(centered)
            setRemoved(false)
        } catch {
            toast.error(t("user.messages.invalidAvatar"))
        } finally {
            setBusy(false)
        }
    }

    async function save(event: React.FormEvent) {
        event.preventDefault()
        if (busy || !changed) return
        const data: ProfileChange = {}
        if (emailChanged) data.email = email.trim()
        if (photo && canvas.current) data.avatar_png = canvas.current.toDataURL("image/png").split(",")[1]
        if (removed) data.avatar_png = ""
        setBusy(true)
        try {
            await updateProfile(data)
            toast.success(t("user.messages.profileUpdated"))
            onClose()
        } catch (error) {
            const code = isAxiosError(error) && error.response?.data?.code
            if (code === "invalid_email") toast.error(t("user.messages.invalidEmail"))
            else if (code === "email_taken") toast.error(t("user.messages.emailTaken"))
            else if (code === "invalid_avatar") toast.error(t("user.messages.invalidAvatar"))
            else toast.error(t("user.messages.profileUpdateFailed"))
        } finally {
            setBusy(false)
        }
    }

    return (
        <form onSubmit={save}>
            <fieldset disabled={busy} className="min-w-0 space-y-4">
                <div className="flex flex-wrap items-center gap-3">
                    {photo ? (
                        <canvas ref={canvas} width={size} height={size} tabIndex={0}
                            aria-label={t("user.fields.avatar")} aria-describedby="crop-hint"
                            className="size-32 cursor-grab touch-none rounded-full bg-muted outline-offset-2 active:cursor-grabbing"
                            onPointerDown={e => {
                                e.currentTarget.setPointerCapture(e.pointerId)
                                drag.current = { x: e.clientX, y: e.clientY }
                            }}
                            onLostPointerCapture={() => { drag.current = null }}
                            onPointerMove={e => {
                                if (!drag.current) return
                                const ratio = size / e.currentTarget.clientWidth
                                move((e.clientX - drag.current.x) * ratio, (e.clientY - drag.current.y) * ratio)
                                drag.current = { x: e.clientX, y: e.clientY }
                            }}
                            onKeyDown={e => {
                                const dx = Number(e.key === "ArrowRight") - Number(e.key === "ArrowLeft")
                                const dy = Number(e.key === "ArrowDown") - Number(e.key === "ArrowUp")
                                if (dx || dy) { e.preventDefault(); move(dx * 4, dy * 4) }
                            }} />
                    ) : (
                        <Avatar className="size-16">
                            <AvatarImage src={removed ? undefined : user.avatar_url ?? undefined} alt={user.username} />
                            <AvatarFallback>{user.username.charAt(0).toUpperCase()}</AvatarFallback>
                        </Avatar>
                    )}
                    <div className="min-w-[10rem] flex-1 space-y-2">
                        <div className="flex flex-wrap gap-2">
                            <input ref={file} type="file" hidden accept="image/png,image/jpeg,image/webp" onChange={e => void selectPhoto(e.currentTarget)} />
                            <Button type="button" size="sm" variant="outline" onClick={() => file.current?.click()}>{t("user.actions.changeAvatar")}</Button>
                            {(photo || (user.avatar_url && !removed)) && (
                                <Button type="button" size="sm" variant="ghost" onClick={() => { setPhoto(null); setRemoved(!!user.avatar_url) }}>
                                    {t("user.actions.removeAvatar")}
                                </Button>
                            )}
                        </div>
                        <p id="crop-hint" className="text-xs text-muted-foreground">{photo ? t("user.messages.cropHint") : t("user.messages.avatarHint")}</p>
                        {photo && <Label className="flex gap-2">{t("user.fields.zoom")}
                            <input type="range" className="min-w-0 flex-1 accent-primary" min="1" max="3" step="0.05" value={crop.zoom} onChange={e => move(0, 0, e.target.valueAsNumber)} />
                        </Label>}
                    </div>
                </div>
                <div className="space-y-2">
                    <Label htmlFor="account-username">{t("auth.login.username")}</Label>
                    <Input id="account-username" readOnly value={user.username} className="bg-muted text-muted-foreground" />
                </div>
                <div className="space-y-2">
                    <Label htmlFor="account-email">{t("user.fields.email")}</Label>
                    <Input id="account-email" type="email" autoComplete="email" maxLength={254} value={email} onChange={e => setEmail(e.target.value)} />
                </div>
                <div className="flex justify-end gap-2 pt-2">
                    <Button type="button" variant="outline" onClick={onClose}>{t("common.cancel")}</Button>
                    <Button type="submit" disabled={!changed || busy}>{t("user.actions.saveProfile")}</Button>
                </div>
            </fieldset>
        </form>
    )
}
