import { useState, useEffect } from "react"
import { useForm, useWatch, type UseFormReturn } from "react-hook-form"
import { useTranslation } from "react-i18next"
import { Loader2, Save } from "lucide-react"

import { Button } from "@/components/ui/button"
import {
    Dialog,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogHeader,
    DialogTitle,
} from "@/components/ui/dialog"
import {
    Form,
    FormControl,
    FormField,
    FormItem,
    FormLabel,
    FormMessage,
} from "@/components/ui/form"
import { Input } from "@/components/ui/input"
import {
    Select,
    SelectContent,
    SelectItem,
    SelectTrigger,
    SelectValue,
} from "@/components/ui/select"
import { Textarea } from "@/components/ui/textarea"
import type { ApiCredential, CredentialType } from "@/api/types"
import { useCreateCredential, useUpdateCredential } from "@/hooks/queries"
import { toast } from "sonner"
import { getCredentialTypeLabel, RUNTIME_CREDENTIAL_TYPES, TRACKER_CREDENTIAL_TYPES } from "./credentialTypeLabels"
import { SourceTypePicker } from "@/components/trackers/SourceTypePicker"
import { useRepositoryDirectory } from "@/hooks/queries"
import { RepositoryAddress } from "./RepositoryAddress"
import { addressType, defaultAddress, normalizeAddress } from "./repositoryAddresses"

interface CredentialDialogProps {
    open: boolean
    onOpenChange: (open: boolean) => void
    credential?: ApiCredential | null
    presetType?: CredentialType
    presetAddress?: string
    onCreated?: (name: string, address: string) => void
}

interface CredentialFormData {
    name: string
    type: CredentialType
    token: string
    instance: string
    registry: string
    username: string
    password: string
    ca_cert: string
    client_cert: string
    client_key: string
    kubeconfig: string
    client_certificate: string
    certificate_authority: string
    api_key: string
    auth_method: 'password' | 'private_key'
    private_key: string
    passphrase: string
    description?: string
}

export function CredentialDialog({ open, onOpenChange, credential, presetType, presetAddress, onCreated }: CredentialDialogProps) {
    const [loading, setLoading] = useState(false)
    const createCredential = useCreateCredential()
    const updateCredential = useUpdateCredential()

    const form = useForm<CredentialFormData>({
        defaultValues: {
            name: "",
            type: "github",
            token: "",
            instance: "",
            registry: "",
            username: "",
            password: "",
            ca_cert: "",
            client_cert: "",
            client_key: "",
            kubeconfig: "",
            client_certificate: "",
            certificate_authority: "",
            api_key: "",
            auth_method: 'private_key',
            private_key: '',
            passphrase: '',
            description: "",
        },
    })

    useEffect(() => {
        if (open) {
            if (credential) {
                form.reset({
                    name: credential.name,
                    type: credential.type,
                    token: "",
                    instance: typeof credential.secrets?.instance === "string" ? credential.secrets.instance : "",
                    registry: typeof credential.secrets?.registry === "string" ? credential.secrets.registry : "",
                    username: "",
                    password: "",
                    ca_cert: "",
                    client_cert: "",
                    client_key: "",
                    kubeconfig: "",
                    client_certificate: "",
                    certificate_authority: "",
                    api_key: "",
                    auth_method: credential.auth_method ?? 'private_key',
                    private_key: '',
                    passphrase: '',
                    description: credential.description || ""
                })
            } else {
                form.reset({
                    name: "",
                    type: presetType ?? "github",
                    token: "",
                    instance: presetAddress ?? "",
                    registry: "",
                    username: "",
                    password: "",
                    ca_cert: "",
                    client_cert: "",
                    client_key: "",
                    kubeconfig: "",
                    client_certificate: "",
                    certificate_authority: "",
                    api_key: "",
                    auth_method: 'private_key',
                    private_key: '',
                    passphrase: '',
                    description: ""
                })
            }
        }
    }, [open, credential, form, presetType, presetAddress])

    const onSubmit = async (data: CredentialFormData) => {
        if (!data.name.trim()) {
            form.setError("name", { message: t("trackers.aggregate.validation.requiredField") })
            return
        }
        const type = addressType(data.type)
        if (type && (data.instance || !credential)) {
            const base = normalizeAddress(type, data.instance)
            if (!base || base.startsWith("http:") || (type === "github" && base === "https://github.com")) {
                form.setError("instance", { message: t(type === "github" ? "credential.fields.enterpriseInstanceRequired" : "repositoryAddress.invalid") })
                return
            }
            data.instance = base
            if (data.type === "gitlab") {
                if (base === "https://gitlab.com") data.registry = "registry.gitlab.com"
                if (data.registry && !normalizeAddress("container", data.registry)) {
                    form.setError("registry", { message: t("repositoryAddress.invalid") })
                    return
                }
                data.registry = normalizeAddress("container", data.registry) ?? ""
            }
            const registryChanged = data.type === "gitlab" && data.registry && credential?.secrets?.registry && data.registry !== credential.secrets.registry
            if (credential?.secrets?.instance && (base !== credential.secrets.instance || registryChanged) && !(type === "container" ? data.password : data.token).trim()) {
                form.setError(type === "container" ? "password" : "token", { message: t("repositoryAddress.rotate") })
                return
            }
        }
        if (data.type === "github_enterprise" && !credential && !data.token.trim()) {
            form.setError("token", { message: t("credential.fields.enterpriseTokenRequired") })
            return
        }
        setLoading(true)
        try {
            const payload = buildCredentialPayload(data)
            if (credential) {
                const updateData = {
                    type: payload.type,
                    description: payload.description,
                    ...(payload.token ? { token: payload.token } : {}),
                    ...(Object.keys(payload.secrets || {}).length > 0 ? { secrets: payload.secrets } : {}),
                }
                await updateCredential.mutateAsync({ id: credential.id, data: updateData })
            } else {
                await createCredential.mutateAsync(payload)
                onCreated?.(payload.name, data.instance)
            }
            toast.success(t('common.saved'))
            onOpenChange(false)
        } catch (error: unknown) {
            // Axios errors contain the request body (including credentials).
            console.error("Failed to save credential")
            // Handle duplicate name error if we had it, or generic
            const err = error as { response?: { status?: number; data?: { detail?: string } } }
            if (err.response?.status === 400) {
                toast.error(err.response.data?.detail || t('common.unexpectedError'));
            } else {
                toast.error(t('common.unexpectedError'));
            }
        } finally {
            setLoading(false)
        }
    }

    const { t } = useTranslation()
    const selectedType = useWatch({ control: form.control, name: "type" })
    const instance = useWatch({ control: form.control, name: "instance" })
    const type = addressType(selectedType)
    const directory = useRepositoryDirectory(open && !!type)

    return (
        <Dialog open={open} onOpenChange={onOpenChange}>
            <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-[720px]">
                <DialogHeader>
                    <DialogTitle>{credential ? t('credential.editTitle') : t('credential.addTitle')}</DialogTitle>
                    <DialogDescription>
                        {t('credential.description')}
                    </DialogDescription>
                </DialogHeader>

                <Form {...form}>
                    <form onSubmit={event => { event.stopPropagation(); void form.handleSubmit(onSubmit)(event) }} className="space-y-5">
                        <div className="rounded-lg border border-border/50 bg-card/80 p-4">
                            <div className="mb-4 space-y-1">
                                <h3 className="text-sm font-semibold">{t('credential.sections.basic')}</h3>
                            </div>

                            <div className="grid gap-4 sm:grid-cols-2">
                                <FormField
                                    control={form.control}
                                    name="name"
                                    render={({ field }) => (
                                        <FormItem>
                                            <FormLabel>{t('credential.fields.name')}</FormLabel>
                                            <FormControl>
                                                <Input placeholder={t('credential.fields.namePlaceholder')} {...field} disabled={!!credential} />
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
                                            <FormLabel>{t('credential.fields.type')}</FormLabel>
                                            <SourceTypePicker<CredentialType> value={field.value} disabled={!!credential || !!presetType}
                                                label={type => getCredentialTypeLabel(t, type)}
                                                onChange={type => {
                                                    if (type !== field.value) {
                                                        form.resetField("token")
                                                        const kind = addressType(type)
                                                        form.setValue("instance", kind && kind !== "github" ? defaultAddress(kind) : "")
                                                        form.setValue("registry", "")
                                                        form.clearErrors()
                                                    }
                                                    field.onChange(type)
                                                }}
                                                groups={[
                                                    { label: t("credentials.filters.categoryTracker"), items: TRACKER_CREDENTIAL_TYPES },
                                                    { label: t("credentials.filters.categoryRuntime"), items: RUNTIME_CREDENTIAL_TYPES },
                                                    { label: t("credentials.filters.categorySsh"), items: ["ssh"] },
                                                ]}
                                            />
                                            <FormMessage />
                                        </FormItem>
                                    )}
                                />
                            </div>

                            <FormField
                                control={form.control}
                                name="description"
                                render={({ field }) => (
                                    <FormItem className="mt-4">
                                        <FormLabel>{t('credential.fields.description')}</FormLabel>
                                        <FormControl>
                                            <Textarea placeholder={t('credential.fields.descriptionPlaceholder')} {...field} />
                                        </FormControl>
                                        <FormMessage />
                                    </FormItem>
                                )}
                            />
                        </div>

                        <div className="rounded-lg border border-border/50 bg-card/80 p-4">
                            <div className="mb-4 space-y-1">
                                <h3 className="text-sm font-semibold">{t('credential.sections.authentication')}</h3>
                                <p className="text-sm text-muted-foreground">{getCredentialAuthDescription(t, selectedType)}</p>
                            </div>

                            {type && (
                                <FormField control={form.control} name="instance" render={({ field }) => (
                                    <FormItem className="mb-4">
                                        <FormLabel>{t(type === "container" ? "tracker.fields.registry" : type === "helm" ? "tracker.fields.chartRepo" : "tracker.fields.instanceUrl")}</FormLabel>
                                        <RepositoryAddress type={type} directory={directory.data} value={field.value}
                                            enterpriseOnly={type === "github"} placeholder={credential ? t(credential.secrets?.instance ? "credential.fields.tokenUnchanged" : "repositoryAddress.unbound") : type === "github" ? "https://github.example.com" : ""}
                                            onBlur={field.onBlur} onChange={value => {
                                                if (type === "gitlab" && normalizeAddress(type, field.value) !== normalizeAddress(type, value)) form.setValue("registry", "")
                                                field.onChange(value)
                                            }} />
                                        <FormMessage />
                                    </FormItem>
                                )} />
                            )}
                            {type === "gitlab" && instance && normalizeAddress(type, instance) !== "https://gitlab.com" && (
                                <FormField control={form.control} name="registry" render={({ field }) => (
                                    <FormItem className="mb-4">
                                        <FormLabel>{t("repositoryAddress.gitlabRegistry")}</FormLabel>
                                        <RepositoryAddress type="container" directory={directory.data} value={field.value} placeholder="registry.example.com"
                                            onChange={field.onChange} onBlur={field.onBlur} />
                                        <FormMessage />
                                    </FormItem>
                                )} />
                            )}
                            <CredentialSecretFields
                                selectedType={selectedType}
                                credential={credential}
                                form={form}
                            />
                        </div>

                        <DialogFooter>
                            <Button type="submit" disabled={loading}>
                                {loading ? <Loader2 className="h-4 w-4 animate-spin" /> : <Save className="h-4 w-4" />}
                                {t('credential.save')}
                            </Button>
                        </DialogFooter>
                    </form>
                </Form>
            </DialogContent>
        </Dialog>
    )
}


function getCredentialAuthDescription(t: (key: string) => string, selectedType: CredentialType): string {
    if (selectedType === 'ssh' || selectedType.endsWith("_runtime")) {
        return t('credential.hints.connectionAuthentication')
    }
    return t('credential.hints.trackerAuthentication')
}

function CredentialSecretFields({
    selectedType,
    credential,
    form,
}: {
    selectedType: CredentialType
    credential?: ApiCredential | null
    form: UseFormReturn<CredentialFormData>
}) {
    const { t } = useTranslation()

    if (selectedType === 'ssh') return <SSHSecretFields form={form} />

    if (selectedType === "github_enterprise") {
        return <SecretInput form={form} name="token" type="password" label={t('credential.fields.token')}
            placeholder={credential ? t('credential.fields.tokenUnchanged') : t('credential.fields.tokenPlaceholder_github')} />
    }

    if (selectedType === "kubernetes_runtime") {
        return (
            <div className="space-y-4">
                <SecretTextarea form={form} name="kubeconfig" label={t('credential.fields.kubeconfig')} placeholder={t('credential.placeholders.kubeconfig')} />
                <div className="grid gap-4 sm:grid-cols-2">
                    <SecretInput form={form} name="token" label={t('credential.fields.token')} placeholder={credential ? t('credential.fields.tokenUnchanged') : t('credential.fields.tokenPlaceholder')} />
                    <SecretInput form={form} name="client_certificate" label={t('credential.fields.clientCertificate')} placeholder={credential ? t('credential.fields.tokenUnchanged') : t('credential.placeholders.clientCertificate')} />
                    <SecretInput form={form} name="client_key" label={t('credential.fields.clientKey')} placeholder={credential ? t('credential.fields.tokenUnchanged') : t('credential.placeholders.clientKey')} />
                    <SecretInput form={form} name="certificate_authority" label={t('credential.fields.certificateAuthority')} placeholder={credential ? t('credential.fields.tokenUnchanged') : t('credential.placeholders.certificateAuthority')} />
                </div>
            </div>
        )
    }

    if (selectedType === "portainer_runtime") {
        return (
            <div className="grid gap-4 sm:grid-cols-2">
                <SecretInput form={form} name="api_key" label={t('credential.fields.apiKey')} placeholder={credential ? t('credential.fields.tokenUnchanged') : t('credential.placeholders.apiKey')} />
            </div>
        )
    }

    if (selectedType === "docker_runtime" || selectedType === "podman_runtime") {
        return (
            <div className="space-y-4">
                <div className="grid gap-4 sm:grid-cols-2">
                    <SecretInput form={form} name="username" label={t('credential.fields.username')} placeholder={t('credential.placeholders.username')} />
                    <SecretInput form={form} name="password" label={t('credential.fields.password')} type="password" placeholder={credential ? t('credential.fields.tokenUnchanged') : t('credential.placeholders.password')} />
                    <SecretInput form={form} name="token" label={t('credential.fields.token')} placeholder={credential ? t('credential.fields.tokenUnchanged') : t('credential.fields.tokenPlaceholder')} />
                </div>
                <div className="grid gap-4 sm:grid-cols-3">
                    <SecretInput form={form} name="ca_cert" label={t('credential.fields.caCert')} placeholder={credential ? t('credential.fields.tokenUnchanged') : t('credential.placeholders.caCert')} />
                    <SecretInput form={form} name="client_cert" label={t('credential.fields.clientCertificate')} placeholder={credential ? t('credential.fields.tokenUnchanged') : t('credential.placeholders.clientCertificate')} />
                    <SecretInput form={form} name="client_key" label={t('credential.fields.clientKey')} placeholder={credential ? t('credential.fields.tokenUnchanged') : t('credential.placeholders.clientKey')} />
                </div>
            </div>
        )
    }

    if (selectedType === "docker") {
        return (
            <div className="grid gap-4 sm:grid-cols-2">
                <SecretInput form={form} name="username" label={t('credential.fields.username')} placeholder={t('credential.placeholders.registryUsername')} />
                <SecretInput form={form} name="password" label={t('credential.fields.passwordOrPat')} type="password" placeholder={credential ? t('credential.fields.tokenUnchanged') : t('credential.placeholders.registryPasswordOrPat')} />
            </div>
        )
    }

    return (
        <SecretInput
            form={form}
            name="token"
            label={t('credential.fields.token')}
            placeholder={credential ? t('credential.fields.tokenUnchanged') : t(`credential.fields.tokenPlaceholder_${selectedType}` as const)}
        />
    )
}

function SSHSecretFields({ form }: { form: UseFormReturn<CredentialFormData> }) {
    const { t } = useTranslation()
    const method = useWatch({ control: form.control, name: 'auth_method' })
    return <div className="space-y-4">
        <FormField control={form.control} name="auth_method" render={({field}) => (
            <FormItem><FormLabel>{t('ssh.authMethod')}</FormLabel>
                <Select value={field.value} onValueChange={field.onChange}>
                    <FormControl><SelectTrigger><SelectValue /></SelectTrigger></FormControl>
                    <SelectContent><SelectItem value="private_key">{t('ssh.privateKey')}</SelectItem>
                        <SelectItem value="password">{t('ssh.password')}</SelectItem></SelectContent>
                </Select><FormMessage />
            </FormItem>
        )} />
        {method === 'password' ? <SecretInput form={form} name="password" type="password" label={t('ssh.password')} placeholder={t('ssh.unchanged')} /> : <>
            <SecretTextarea form={form} name="private_key" label={t('ssh.privateKey')} placeholder={t('ssh.unchanged')} />
            <SecretInput form={form} name="passphrase" type="password" label={t('ssh.passphrase')} placeholder={t('ssh.unchanged')} />
        </>}
    </div>
}

function SecretInput({
    form,
    name,
    label,
    placeholder,
    type = "text",
}: {
    form: UseFormReturn<CredentialFormData>
    name: keyof CredentialFormData
    label: string
    placeholder: string
    type?: string
}) {
    return (
        <FormField
            control={form.control}
            name={name}
            render={({ field }) => (
                <FormItem>
                    <FormLabel>{label}</FormLabel>
                    <FormControl>
                        <Input type={type} placeholder={placeholder} {...field} value={typeof field.value === "string" ? field.value : ""} />
                    </FormControl>
                    <FormMessage />
                </FormItem>
            )}
        />
    )
}

function SecretTextarea({
    form,
    name,
    label,
    placeholder,
}: {
    form: UseFormReturn<CredentialFormData>
    name: keyof CredentialFormData
    label: string
    placeholder: string
}) {
    return (
        <FormField
            control={form.control}
            name={name}
            render={({ field }) => (
                <FormItem>
                    <FormLabel>{label}</FormLabel>
                    <FormControl>
                        <Textarea className="min-h-32 font-mono text-xs" placeholder={placeholder} {...field} value={typeof field.value === "string" ? field.value : ""} />
                    </FormControl>
                    <FormMessage />
                </FormItem>
            )}
        />
    )
}

function buildCredentialPayload(data: CredentialFormData) {
    const secrets: Record<string, string> = {}
    const assign = (key: keyof CredentialFormData) => {
        const value = data[key]
        if (typeof value === "string" && value.trim()) {
            secrets[key] = value.trim()
        }
    }

    if (addressType(data.type)) assign("instance")
    if (data.type === "gitlab" && data.instance) secrets.registry = data.registry
    if (data.type === 'ssh') {
        secrets.auth_method = data.auth_method
        for (const key of data.auth_method === 'password' ? ['password'] as const : ['private_key', 'passphrase'] as const) {
            if (data[key]) secrets[key] = data[key]
        }
    } else if (data.type === "kubernetes_runtime") {
        assign("kubeconfig")
        assign("token")
        assign("client_certificate")
        assign("client_key")
        assign("certificate_authority")
    } else if (data.type === "portainer_runtime") {
        assign("api_key")
    } else if (data.type === "docker_runtime" || data.type === "podman_runtime") {
        assign("username")
        assign("password")
        assign("token")
        assign("ca_cert")
        assign("client_cert")
        assign("client_key")
    } else if (data.type === "docker") {
        assign("username")
        assign("password")
    }

    return {
        name: data.name.trim(),
        type: data.type,
        token: data.type === "docker" || data.type === 'ssh' ? "" : data.token.trim(),
        secrets,
        description: data.description?.trim() || null,
    }
}
