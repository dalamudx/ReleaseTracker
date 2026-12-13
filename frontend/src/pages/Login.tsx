import { useState } from "react"
import { useQuery } from "@tanstack/react-query"
import { useLocation, useNavigate, type Location } from "react-router"
import { useAuth } from "@/context/auth-context"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { ArrowRight, Loader2 } from "lucide-react"
import { motion } from "framer-motion"
import { useTranslation } from "react-i18next"
import { assetPath } from "@/lib/base-path"
import { OnlineRestoreProgress } from "@/components/settings/OnlineRestoreControls"
import { saveReceipt } from "@/hooks/restore-receipt"
import { OIDCLoginButton } from "@/components/auth/OIDCLoginButton"
import { getOIDCProviders, initiateOIDCLogin } from "@/api/oidc"
import { api } from "@/api/client"
import { AdminSetupForm } from "@/components/auth/AdminSetupForm"

export function LoginPage() {
    const { t } = useTranslation()
    const navigate = useNavigate()
    const location = useLocation()
    const { login, isLoading } = useAuth()
    const [formData, setFormData] = useState({ username: "", password: "" })
    const [isSubmitting, setIsSubmitting] = useState(false)
    const [oidcLoginInProgress, setOidcLoginInProgress] = useState<string | null>(null)
    const status = useQuery({ queryKey: ['admin-setup'], queryFn: api.setupStatus, gcTime: 0 })
    const showLogin = status.isSuccess && !status.data.required
    const { data: oidcProviders = [] } = useQuery({
        queryKey: ['login-providers'], queryFn: getOIDCProviders, enabled: showLogin, retry: false,
    })

    const handleSubmit = async (e: React.FormEvent) => {
        e.preventDefault()
        setIsSubmitting(true)
        try {
            const from = (location.state as { from?: Location })?.from
            const destination = from ? `${from.pathname}${from.search}${from.hash}` : "/"
            await login(formData)
            saveReceipt(null)
            navigate(destination)
        } catch {
            // Error handled in login function
        } finally {
            setIsSubmitting(false)
        }
    }

    const handleOIDCLogin = (providerSlug: string) => {
        setOidcLoginInProgress(providerSlug)
        initiateOIDCLogin(providerSlug)
    }

    const handleInputChange = (e: React.ChangeEvent<HTMLInputElement>) => {
        const { name, value } = e.target
        setFormData(prev => ({ ...prev, [name]: value }))
    }

    return (
        <div className="relative min-h-screen flex items-center justify-center overflow-hidden bg-background">
            {/* Dynamic background */}
            <div className="absolute inset-0 w-full h-full overflow-hidden">
                <div className="absolute top-0 -left-4 w-72 h-72 bg-primary/20 rounded-full mix-blend-multiply filter blur-3xl opacity-30 animate-blob dark:mix-blend-color-dodge"></div>
                <div className="absolute top-0 -right-4 w-72 h-72 bg-secondary/20 rounded-full mix-blend-multiply filter blur-3xl opacity-30 animate-blob animation-delay-2000 dark:mix-blend-color-dodge"></div>
                <div className="absolute -bottom-8 left-20 w-72 h-72 bg-accent/20 rounded-full mix-blend-multiply filter blur-3xl opacity-30 animate-blob animation-delay-4000 dark:mix-blend-color-dodge"></div>
            </div>

            <motion.div
                initial={{ opacity: 0, y: 20 }}
                animate={{ opacity: 1, y: 0 }}
                transition={{ duration: 0.5 }}
                className="relative z-10 w-full max-w-md px-4 py-6"
            >
                <div className="bg-card/50 backdrop-blur-xl border border-border/50 rounded-2xl shadow-xl overflow-hidden">
                    <div className="p-8 sm:p-10">
                        <div className="flex flex-col items-center mb-8 space-y-2">
                            <motion.div
                                initial={{ scale: 0 }}
                                animate={{ scale: 1 }}
                                transition={{ type: "spring", stiffness: 260, damping: 20, delay: 0.1 }}
                                className="p-3 bg-primary/10 rounded-xl shadow-sm"
                            >
                                <img src={assetPath("logo.svg")} alt="App Logo" className="h-10 w-10" />
                            </motion.div>
                            <h1 className="text-3xl font-bold tracking-tight text-foreground">{t('auth.login.title')}</h1>
                            <p className="text-sm text-muted-foreground text-center">
                                {t(status.data?.required ? 'auth.setup.subtitle' : 'auth.login.subtitle')}
                            </p>
                        </div>

                        <OnlineRestoreProgress />
                        {status.isPending && <Loader2 className="mx-auto size-5 animate-spin" role="status" aria-label={t('common.loading')} />}
                        {status.isError && (
                            <div className="text-center space-y-3">
                                <p role="alert">{t('auth.setup.loadFailed')}</p>
                                <Button onClick={() => status.refetch()}>{t('common.retry')}</Button>
                            </div>
                        )}
                        {status.data?.required && (
                            <AdminSetupForm expired={status.data.expired} refresh={() => status.refetch()} />
                        )}
                        {showLogin && <form onSubmit={handleSubmit} className="space-y-6">
                            <div className="space-y-2">
                                <Label htmlFor="username">{t('auth.login.username')}</Label>
                                <Input
                                    id="username"
                                    name="username"
                                    type="text"
                                    placeholder={t('auth.login.usernamePlaceholder')}
                                    value={formData.username}
                                    onChange={handleInputChange}
                                    required
                                    className="bg-background/50 border-input focus:ring-primary/20"
                                />
                            </div>
                            <div className="space-y-2">
                                <Label htmlFor="password">{t('auth.login.password')}</Label>
                                <Input
                                    id="password"
                                    name="password"
                                    type="password"
                                    placeholder={t('auth.login.passwordPlaceholder')}
                                    value={formData.password}
                                    onChange={handleInputChange}
                                    required
                                    className="bg-background/50 border-input focus:ring-primary/20"
                                />
                            </div>

                            <div className="flex justify-center">
                                <Button
                                    type="submit"
                                    className="w-1/2 h-11 transition-all duration-200 hover:scale-[1.02] active:scale-[0.98]"
                                    disabled={isSubmitting || isLoading}
                                >
                                    {isSubmitting ? (
                                        <>
                                            <Loader2 className="h-4 w-4 animate-spin" />
                                            {t('auth.login.submitting')}
                                        </>
                                    ) : (
                                        <>
                                            {t('auth.login.submit')}
                                            <ArrowRight className="ml-2 h-4 w-4" />
                                        </>
                                    )}
                                </Button>
                            </div>
                        </form>}

                        {/* OIDC provider login area */}
                        {showLogin && oidcProviders.length > 0 && (
                            <div className="mt-6">
                                <div className="relative my-4">
                                    <div className="absolute inset-0 flex items-center">
                                        <div className="w-full border-t border-border/50"></div>
                                    </div>
                                    <div className="relative flex justify-center text-xs">
                                        <span className="bg-card/50 px-3 text-muted-foreground uppercase tracking-wider">
                                            {t('auth.oidc.orContinueWith')}
                                        </span>
                                    </div>
                                </div>
                                <div className="space-y-2">
                                    {oidcProviders.map((provider) => (
                                        <OIDCLoginButton
                                            key={provider.slug}
                                            provider={provider}
                                            onLogin={handleOIDCLogin}
                                            isLoading={oidcLoginInProgress === provider.slug}
                                        />
                                    ))}
                                </div>
                            </div>
                        )}
                    </div>
                </div>
            </motion.div>

            <style>{`
                @keyframes blob {
                    0% { transform: translate(0px, 0px) scale(1); }
                    33% { transform: translate(30px, -50px) scale(1.1); }
                    66% { transform: translate(-20px, 20px) scale(0.9); }
                    100% { transform: translate(0px, 0px) scale(1); }
                }
                .animate-blob { animation: blob 7s infinite; }
                .animation-delay-2000 { animation-delay: 2s; }
                .animation-delay-4000 { animation-delay: 4s; }
            `}</style>
        </div>
    )
}
