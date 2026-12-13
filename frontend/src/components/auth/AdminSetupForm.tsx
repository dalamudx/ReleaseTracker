import { useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { useNavigate } from 'react-router'
import { isAxiosError } from 'axios'
import { Eye, EyeOff, Loader2 } from 'lucide-react'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { useAuth } from '@/context/auth-context'
import { saveReceipt } from '@/hooks/restore-receipt'
import { validPasswordLength } from '@/lib/password'

export function AdminSetupForm({ expired, refresh }: { expired: boolean; refresh: () => void }) {
    const { t } = useTranslation()
    const { setup, isLoading } = useAuth()
    const navigate = useNavigate()
    const [show, setShow] = useState(false)
    const [busy, setBusy] = useState(false)
    const [error, setError] = useState('')

    async function submit(event: FormEvent<HTMLFormElement>) {
        event.preventDefault()
        const fields = new FormData(event.currentTarget)
        const password = String(fields.get('password'))
        if (!validPasswordLength(password)) return setError(t('user.messages.passwordLength'))
        if (password !== fields.get('confirm')) return setError(t('user.messages.passwordMismatch'))
        setBusy(true)
        setError('')
        try {
            await setup({ setup_code: String(fields.get('setup_code')).trim(), password })
            saveReceipt(null)
            navigate('/', { replace: true })
        } catch (err) {
            const response = isAxiosError(err) ? err.response : undefined
            if (response?.status === 409) {
                toast.info(t('auth.setup.complete'))
                refresh()
            } else if (response?.status === 410) {
                setError(t('auth.setup.expired'))
                refresh()
            } else if (response?.status === 429) {
                setError(t('auth.setup.limited'))
            } else if (response?.data?.detail === 'invalid_setup_code') {
                setError(t('auth.setup.invalid'))
            } else if (response?.data?.detail === 'password_matches_setup_code') {
                setError(t('auth.setup.samePassword'))
            } else {
                setError(t('auth.setup.failed'))
            }
        } finally {
            setBusy(false)
        }
    }

    if (expired) return <p role="alert" className="text-sm">{t('auth.setup.expired')}</p>

    return (
        <form onSubmit={submit} className="space-y-5">
            <input type="hidden" name="username" autoComplete="username" value="admin" />
            <div className="space-y-2">
                <Label htmlFor="setup_code">{t('auth.setup.code')}</Label>
                <Input id="setup_code" name="setup_code" autoComplete="one-time-code" autoCapitalize="characters"
                    spellCheck={false} required aria-describedby="code-hint" placeholder="RT-XXXX-XXXX-XXXX-XXXX" />
                <p id="code-hint" className="text-sm text-muted-foreground">{t('auth.setup.codeHint')}</p>
            </div>
            <div className="space-y-2">
                <Label htmlFor="password">{t('auth.setup.password')}</Label>
                <div className="relative">
                    <Input id="password" name="password" autoComplete="new-password" type={show ? 'text' : 'password'}
                        aria-describedby="password-hint" required className="pr-11" />
                    <Button type="button" variant="ghost" size="icon" className="absolute right-0 top-0"
                        aria-label={t(show ? 'auth.setup.hide' : 'auth.setup.show')} onClick={() => setShow(!show)}>
                        {show ? <EyeOff /> : <Eye />}
                    </Button>
                </div>
                <p id="password-hint" className="text-sm text-muted-foreground">{t('user.messages.passwordLength')}</p>
            </div>
            <div className="space-y-2">
                <Label htmlFor="confirm">{t('auth.setup.confirm')}</Label>
                <Input id="confirm" name="confirm" autoComplete="new-password" type={show ? 'text' : 'password'} required />
            </div>
            {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
            <Button type="submit" disabled={busy || isLoading} className="w-full h-11">
                {busy && <Loader2 className="animate-spin" />}
                {t('auth.setup.submit')}
            </Button>
        </form>
    )
}
