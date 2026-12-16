import { useEffect, useEffectEvent, useRef, useState } from "react"
import { Loader2, RefreshCw, Save } from "lucide-react"
import { useForm, useWatch, type UseFormReturn } from "react-hook-form"
import { useTranslation } from "react-i18next"

import { api } from "@/api/client"
import type {
    ApiCredential,
    PortainerEndpointDiscoveryItem,
    DeploymentEnvironment,
    DeploymentEnvironmentType,
} from "@/api/types"
import { Button } from "@/components/ui/button"
import {
    Combobox,
    ComboboxChip,
    ComboboxChips,
    ComboboxContent,
    ComboboxEmpty,
    ComboboxItem,
    ComboboxList,
    useComboboxAnchor,
} from "@/components/ui/combobox"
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
    FormDescription,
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
import { Switch } from "@/components/ui/switch"
import { Textarea } from "@/components/ui/textarea"
import {
    buildPayload,
    buildUpdatePayload,
    type DeploymentEnvironmentFormValues,
} from "./deploymentEnvironmentHelpers"
import { toast } from "sonner"
import { SSHConnectionFields } from './SSHConnectionFields'

interface DeploymentEnvironmentDialogProps {
    open: boolean
    onOpenChange: (open: boolean) => void
    deploymentEnvironment: DeploymentEnvironment | null
    /**
     * Optional hook invoked after a successful create/update so the caller can
     * invalidate any cached queries. Prefer invalidating the React Query cache
     * over refetching manually.
     */
    onSuccess?: () => void | Promise<void>
}

const DEFAULT_VALUES: DeploymentEnvironmentFormValues = {
    name: "",
    type: "docker",
    enabled: true,
    description: "",
    credential_id: "",
    socket: "",
    tls_verify: false,
    api_version: "",
    context: "",
    namespaces: [],
    in_cluster: false,
    base_url: "",
    endpoint_id: "",
    endpoint_name: "",
    ssh_host: '', ssh_port: '22', ssh_username: '', ssh_host_key: '', ssh_proxy_id: '', ssh_allow_proxy: false,
}

export function DeploymentEnvironmentDialog({ open, onOpenChange, deploymentEnvironment, onSuccess }: DeploymentEnvironmentDialogProps) {
    const { t } = useTranslation()
    const [loading, setLoading] = useState(false)
    const [discoveringNamespaces, setDiscoveringNamespaces] = useState(false)
    const [discoveredNamespaces, setDiscoveredNamespaces] = useState<string[]>([])
    const [discoveringPortainerEndpoints, setDiscoveringPortainerEndpoints] = useState(false)
    const [discoveredPortainerEndpoints, setDiscoveredPortainerEndpoints] = useState<PortainerEndpointDiscoveryItem[]>([])
    const [credentials, setCredentials] = useState<ApiCredential[]>([])
    const dialogContentRef = useRef<HTMLDivElement | null>(null)

    const form = useForm<DeploymentEnvironmentFormValues>({
        defaultValues: DEFAULT_VALUES,
    })

    const reportCredentialLoadError = useEffectEvent((error: unknown) => {
        console.error('Failed to load credentials', error)
        toast.error(t('common.unexpectedError'))
    })

    useEffect(() => {
        if (!open) {
            return
        }

        api.getCredentials({ limit: 100 })
            .then((result) => setCredentials(result.items))
            .catch(reportCredentialLoadError)

        if (!deploymentEnvironment) {
            form.reset(DEFAULT_VALUES)
            return
        }

        form.reset({
            ...DEFAULT_VALUES,
            name: deploymentEnvironment.name,
            type: deploymentEnvironment.type,
            enabled: deploymentEnvironment.enabled,
            description: deploymentEnvironment.description || "",
            credential_id: deploymentEnvironment.credential_id ? String(deploymentEnvironment.credential_id) : "",
            socket: getStringValue(deploymentEnvironment.config.socket) || getStringValue(deploymentEnvironment.config.host),
            tls_verify: deploymentEnvironment.config.tls_verify === true,
            api_version: getStringValue(deploymentEnvironment.config.api_version),
            context: getStringValue(deploymentEnvironment.config.context),
            namespaces: getArrayStringValues(deploymentEnvironment.config.namespaces).length > 0
                ? getArrayStringValues(deploymentEnvironment.config.namespaces)
                : (getStringValue(deploymentEnvironment.config.namespace) ? [getStringValue(deploymentEnvironment.config.namespace)] : []),
            in_cluster: deploymentEnvironment.config.in_cluster === true,
            base_url: getStringValue(deploymentEnvironment.config.base_url),
            endpoint_id: stringifyInteger(deploymentEnvironment.config.endpoint_id),
            endpoint_name: getStringValue(deploymentEnvironment.config.endpoint_name),
            ssh_host: getStringValue(deploymentEnvironment.config.host),
            ssh_port: stringifyInteger(deploymentEnvironment.config.port) || '22',
            ssh_username: getStringValue(deploymentEnvironment.config.username),
            ssh_host_key: getStringValue(deploymentEnvironment.config.host_key),
            ssh_proxy_id: stringifyInteger(deploymentEnvironment.config.proxy_connection_id),
            ssh_allow_proxy: deploymentEnvironment.config.allow_proxy === true,
        })
    }, [open, deploymentEnvironment, form])

    const selectedType = useWatch({ control: form.control, name: 'type' })
    const useInClusterAuth = useWatch({ control: form.control, name: 'in_cluster' })
    const portainerBaseUrl = useWatch({ control: form.control, name: 'base_url' })
    const portainerCredentialId = useWatch({ control: form.control, name: 'credential_id' })

    useEffect(() => {
        if (selectedType === 'kubernetes' && useInClusterAuth) {
            form.setValue('credential_id', '')
        }
    }, [selectedType, useInClusterAuth, form])

    useEffect(() => {
        void Promise.resolve().then(() => {
            setDiscoveredPortainerEndpoints(preserveSelectedPortainerEndpoint([], form.getValues('endpoint_id'), form.getValues('endpoint_name')))
        })
    }, [portainerBaseUrl, portainerCredentialId, form])

    useEffect(() => {
        if (!open) {
            void Promise.resolve().then(() => {
                setDiscoveringNamespaces(false)
                setDiscoveredNamespaces([])
                setDiscoveringPortainerEndpoints(false)
                setDiscoveredPortainerEndpoints([])
            })
        }
    }, [open])

    const onSubmit = async (values: DeploymentEnvironmentFormValues) => {
        const validationError = validateRuntimeCredentialSelection(values)
        if (validationError) {
            toast.error(t(validationError))
            return
        }

        setLoading(true)

        try {
            const payload = buildPayload(values)

            if (deploymentEnvironment) {
                const updatePayload = buildUpdatePayload(payload)
                await api.updateDeploymentEnvironment(deploymentEnvironment.id, updatePayload)
                toast.success(t('deploymentEnvironments.dialog.updateSuccess'))
            } else {
                await api.createDeploymentEnvironment(payload)
                toast.success(t('deploymentEnvironments.dialog.createSuccess'))
            }

            await onSuccess?.()
            onOpenChange(false)
        } catch (error: unknown) {
            console.error('Failed to save deployment environment', error)
            const detail = (error as { response?: { data?: { detail?: string } } })?.response?.data?.detail
            toast.error(detail || t('common.unexpectedError'))
        } finally {
            setLoading(false)
        }
    }

    const handleDiscoverNamespaces = async () => {
        const values = form.getValues()
        const hasSelectedCredential = Boolean(values.credential_id.trim())
        if (!values.in_cluster && !hasSelectedCredential) {
            toast.error(t('deploymentEnvironments.dialog.errors.kubeconfigRequiredForNamespaceDiscovery'))
            return
        }

        setDiscoveringNamespaces(true)

        try {
            const payload = buildPayload(values)
            const result = await api.discoverKubernetesNamespaces({
                ...(deploymentEnvironment ? { id: deploymentEnvironment.id } : {}),
                ...payload,
            })
            setDiscoveredNamespaces(result.items)
        } catch (error: unknown) {
            console.error('Failed to discover kubernetes namespaces', error)
            const detail = (error as { response?: { data?: { detail?: string } } })?.response?.data?.detail
            toast.error(detail || t('common.unexpectedError'))
        } finally {
            setDiscoveringNamespaces(false)
        }
    }

    const handleDiscoverPortainerEndpoints = async () => {
        const values = form.getValues()
        if (!values.base_url.trim()) {
            toast.error(t('deploymentEnvironments.dialog.errors.portainerBaseUrlRequiredForEndpointDiscovery'))
            return
        }
        if (!values.credential_id.trim()) {
            toast.error(t('deploymentEnvironments.dialog.errors.portainerCredentialRequiredForEndpointDiscovery'))
            return
        }

        setDiscoveringPortainerEndpoints(true)

        try {
            const payload = buildPayload(values)
            const result = await api.discoverPortainerEndpoints({
                ...(deploymentEnvironment ? { id: deploymentEnvironment.id } : {}),
                ...payload,
            })
            setDiscoveredPortainerEndpoints(result.items)
            const selectedEndpointId = parsePositiveInteger(values.endpoint_id)
            const currentEndpoint = selectedEndpointId === null
                ? null
                : result.items.find((endpoint) => endpoint.id === selectedEndpointId)
            if (currentEndpoint) {
                form.setValue('endpoint_name', currentEndpoint.name, { shouldDirty: true })
            } else if (result.items.length === 1) {
                form.setValue('endpoint_id', String(result.items[0].id), { shouldDirty: true })
                form.setValue('endpoint_name', result.items[0].name, { shouldDirty: true })
            }
        } catch (error: unknown) {
            console.error('Failed to discover Portainer endpoints', error)
            const detail = (error as { response?: { data?: { detail?: string } } })?.response?.data?.detail
            toast.error(detail || t('common.unexpectedError'))
        } finally {
            setDiscoveringPortainerEndpoints(false)
        }
    }

    return (
        <Dialog open={open} onOpenChange={onOpenChange}>
            <DialogContent ref={dialogContentRef} className="max-h-[90vh] overflow-y-auto sm:max-w-[760px] lg:max-w-[880px]">
                <DialogHeader>
                    <DialogTitle>
                        {deploymentEnvironment ? t('deploymentEnvironments.dialog.editTitle') : t('deploymentEnvironments.dialog.addTitle')}
                    </DialogTitle>
                    <DialogDescription className="sr-only">{t("deploymentEnvironments.dialog.description")}</DialogDescription>
                </DialogHeader>

                <Form {...form}>
                    <form onSubmit={form.handleSubmit(onSubmit)} className="space-y-5">
                        <div className="grid gap-4 sm:grid-cols-2">
                            <FormField
                                control={form.control}
                                name="name"
                                render={({ field }) => (
                                    <FormItem>
                                        <FormLabel>{t('deploymentEnvironments.dialog.fields.name')}</FormLabel>
                                        <FormControl>
                                            <Input placeholder={t('deploymentEnvironments.dialog.placeholders.name')} {...field} />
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
                                        <FormLabel>{t('deploymentEnvironments.dialog.fields.type')}</FormLabel>
                                        <Select value={field.value} onValueChange={(value) => field.onChange(value as DeploymentEnvironmentType)}>
                                            <FormControl>
                                                <SelectTrigger>
                                                    <SelectValue placeholder={t('deploymentEnvironments.dialog.placeholders.type')} />
                                                </SelectTrigger>
                                            </FormControl>
                                            <SelectContent>
                                                <SelectItem value="docker">Docker</SelectItem>
                                                <SelectItem value="podman">Podman</SelectItem>
                                                <SelectItem value="kubernetes">Kubernetes</SelectItem>
                                                <SelectItem value="portainer">Portainer</SelectItem>
                                                <SelectItem value="ssh">SSH</SelectItem>
                                            </SelectContent>
                                        </Select>
                                        <FormMessage />
                                    </FormItem>
                                )}
                            />
                        </div>

                        <FormField
                            control={form.control}
                            name="description"
                            render={({ field }) => (
                                <FormItem>
                                    <FormLabel>{t('common.description')}</FormLabel>
                                    <FormControl>
                                        <Textarea placeholder={t('deploymentEnvironments.dialog.placeholders.description')} {...field} />
                                    </FormControl>
                                    <FormMessage />
                                </FormItem>
                            )}
                        />

                        <FormField
                            control={form.control}
                            name="enabled"
                            render={({ field }) => (
                                <FormItem className="flex items-center justify-between rounded-lg border border-border/50 px-3 py-2.5">
                                    <div className="space-y-1">
                                        <FormLabel>{t('deploymentEnvironments.dialog.fields.enabled')}</FormLabel>
                                        <FormDescription>{t('deploymentEnvironments.dialog.fields.enabledDescription')}</FormDescription>
                                    </div>
                                    <FormControl>
                                        <Switch checked={field.value} onCheckedChange={field.onChange} />
                                    </FormControl>
                                </FormItem>
                            )}
                        />

                        {selectedType === 'ssh' ? (
                            <SSHConnectionFields form={form} credentials={credentials} connection={deploymentEnvironment} />
                        ) : selectedType === 'kubernetes' ? (
                            <KubernetesFields
                                form={form}
                                            credentials={credentials}
                                discoveringNamespaces={discoveringNamespaces}
                                discoveredNamespaces={discoveredNamespaces}
                                onDiscoverNamespaces={handleDiscoverNamespaces}
                                dialogContentRef={dialogContentRef}
                            />
                        ) : selectedType === 'portainer' ? (
                            <PortainerFields
                                form={form}
                                credentials={credentials}
                                discoveringEndpoints={discoveringPortainerEndpoints}
                                discoveredEndpoints={discoveredPortainerEndpoints}
                                onDiscoverEndpoints={handleDiscoverPortainerEndpoints}
                            />
                        ) : (
                            <ContainerRuntimeFields form={form} credentials={credentials} />
                        )}

                        <DialogFooter>
                            <Button type="submit" disabled={loading}>
                                {loading ? <Loader2 className="h-4 w-4 animate-spin" /> : <Save className="h-4 w-4" />}
                                {loading ? t('common.saving') : t('common.save')}
                            </Button>
                        </DialogFooter>
                    </form>
                </Form>
            </DialogContent>
        </Dialog>
    )
}

function ContainerRuntimeFields({
    form,
    credentials,
}: {
    form: UseFormReturn<DeploymentEnvironmentFormValues>
    credentials: ApiCredential[]
}) {
    const { t } = useTranslation()

    return (
        <div className="space-y-5">
            <div className="rounded-lg border border-border/50 bg-card/80 p-4">
                <div className="mb-4 space-y-1">
                    <h3 className="text-sm font-semibold">{t('deploymentEnvironments.dialog.sections.connection')}</h3>
                </div>

                <div className="grid gap-4 sm:grid-cols-2">
                    <FormField
                        control={form.control}
                        name="socket"
                        render={({ field }) => (
                            <FormItem>
                                <FormLabel>{t('deploymentEnvironments.dialog.fields.socket')}</FormLabel>
                                <FormControl>
                                    <Input placeholder={t('deploymentEnvironments.dialog.placeholders.socket')} {...field} />
                                </FormControl>
                                <FormDescription>{t('deploymentEnvironments.dialog.hints.socket')}</FormDescription>
                                <FormMessage />
                            </FormItem>
                        )}
                    />
                </div>

                <div className="mt-4 grid gap-4 sm:grid-cols-2">
                    <FormField
                        control={form.control}
                        name="api_version"
                        render={({ field }) => (
                            <FormItem>
                                <FormLabel>{t('deploymentEnvironments.dialog.fields.apiVersion')}</FormLabel>
                                <FormControl>
                                    <Input placeholder={t('deploymentEnvironments.dialog.placeholders.apiVersion')} {...field} />
                                </FormControl>
                                <FormMessage />
                            </FormItem>
                        )}
                    />

                    <FormField
                        control={form.control}
                        name="tls_verify"
                        render={({ field }) => (
                            <FormItem className="flex items-center justify-between rounded-lg border border-border/50 px-3 py-2.5">
                                <div className="space-y-1">
                                    <FormLabel>{t('deploymentEnvironments.dialog.fields.tlsVerify')}</FormLabel>
                                    <FormDescription>{t('deploymentEnvironments.dialog.hints.tlsVerify')}</FormDescription>
                                </div>
                                <FormControl>
                                    <Switch checked={field.value} onCheckedChange={field.onChange} />
                                </FormControl>
                            </FormItem>
                        )}
                    />
                </div>
            </div>

            <div className="rounded-lg border border-border/50 bg-card/80 p-4">
                <div className="mb-4 space-y-1">
                    <h3 className="text-sm font-semibold">{t('deploymentEnvironments.dialog.sections.authentication')}</h3>
                </div>

                <RuntimeCredentialField
                    form={form}
                    deploymentEnvironmentType={form.watch('type')}
                    credentials={credentials}
                />
            </div>
        </div>
    )
}

function PortainerFields({
    form,
    credentials,
    discoveringEndpoints,
    discoveredEndpoints,
    onDiscoverEndpoints,
}: {
    form: UseFormReturn<DeploymentEnvironmentFormValues>
    credentials: ApiCredential[]
    discoveringEndpoints: boolean
    discoveredEndpoints: PortainerEndpointDiscoveryItem[]
    onDiscoverEndpoints: () => void
}) {
    const { t } = useTranslation()

    const selectedEndpointId = form.watch('endpoint_id')
    const selectedEndpointName = form.watch('endpoint_name')
    const endpointOptions = preserveSelectedPortainerEndpoint(discoveredEndpoints, selectedEndpointId, selectedEndpointName)

    return (
        <div className="space-y-5">
            <div className="rounded-lg border border-border/50 bg-card/80 p-4">
                <div className="mb-4 flex items-center justify-between gap-3">
                    <h3 className="text-sm font-semibold">{t('deploymentEnvironments.dialog.sections.connection')}</h3>
                    <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        onClick={onDiscoverEndpoints}
                        disabled={discoveringEndpoints}
                    >
                        {discoveringEndpoints ? (
                            <Loader2 className="h-4 w-4 animate-spin" />
                        ) : (
                            <RefreshCw className="h-4 w-4" />
                        )}
                        {t('deploymentEnvironments.dialog.actions.discoverPortainerEndpoints')}
                    </Button>
                </div>

                <div className="grid gap-4 sm:grid-cols-2">
                    <FormField
                        control={form.control}
                        name="base_url"
                        render={({ field }) => (
                            <FormItem>
                                <FormLabel>{t('deploymentEnvironments.dialog.fields.baseUrl')}</FormLabel>
                                <FormControl>
                                    <Input placeholder={t('deploymentEnvironments.dialog.placeholders.baseUrl')} {...field} />
                                </FormControl>
                                <FormDescription>{t('deploymentEnvironments.dialog.hints.baseUrl')}</FormDescription>
                                <FormMessage />
                            </FormItem>
                        )}
                    />

                    <FormField
                        control={form.control}
                        name="endpoint_id"
                        render={({ field }) => (
                            <FormItem>
                                <FormLabel>{t('deploymentEnvironments.dialog.fields.endpointName')}</FormLabel>
                                <Select value={field.value} onValueChange={(value) => {
                                    field.onChange(value)
                                    const selectedEndpoint = endpointOptions.find((endpoint) => String(endpoint.id) === value)
                                    form.setValue('endpoint_name', selectedEndpoint?.name || '', { shouldDirty: true })
                                }}>
                                    <FormControl>
                                        <SelectTrigger>
                                            <SelectValue placeholder={t('deploymentEnvironments.dialog.placeholders.endpointName')} />
                                        </SelectTrigger>
                                    </FormControl>
                                    <SelectContent>
                                        {endpointOptions.length === 0 ? (
                                            <SelectItem value="__empty" disabled>
                                                {t('deploymentEnvironments.dialog.empty.portainerEndpoints')}
                                            </SelectItem>
                                        ) : endpointOptions.map((endpoint) => (
                                            <SelectItem key={endpoint.id} value={String(endpoint.id)}>
                                                {formatPortainerEndpointOption(endpoint)}
                                            </SelectItem>
                                        ))}
                                    </SelectContent>
                                </Select>
                                <FormDescription>{t('deploymentEnvironments.dialog.hints.endpointName')}</FormDescription>
                                <FormMessage />
                            </FormItem>
                        )}
                    />
                </div>
            </div>

            <div className="rounded-lg border border-border/50 bg-card/80 p-4">
                <div className="mb-4 space-y-1">
                    <h3 className="text-sm font-semibold">{t('deploymentEnvironments.dialog.sections.authentication')}</h3>
                </div>

                <RuntimeCredentialField
                    form={form}
                    deploymentEnvironmentType="portainer"
                    credentials={credentials}
                />
            </div>
        </div>
    )
}

function KubernetesFields({
    form,
    credentials,
    discoveringNamespaces,
    discoveredNamespaces,
    onDiscoverNamespaces,
    dialogContentRef,
}: {
    form: UseFormReturn<DeploymentEnvironmentFormValues>
    credentials: ApiCredential[]
    discoveringNamespaces: boolean
    discoveredNamespaces: string[]
    onDiscoverNamespaces: () => Promise<void>
    dialogContentRef: React.RefObject<HTMLDivElement | null>
}) {
    const { t } = useTranslation()
    const namespaceAnchor = useComboboxAnchor()
    const useInClusterAuth = form.watch('in_cluster')

    return (
        <div className="space-y-5">
            <div className="rounded-lg border border-border/50 bg-card/80 p-4">
                <div className="mb-4 space-y-1">
                    <h3 className="text-sm font-semibold">{t('deploymentEnvironments.dialog.sections.connection')}</h3>
                </div>

                <div className="grid gap-4 sm:grid-cols-2">
                    <FormField
                        control={form.control}
                        name="context"
                        render={({ field }) => (
                            <FormItem>
                                <FormLabel>{t('deploymentEnvironments.dialog.fields.context')}</FormLabel>
                                <FormControl>
                                    <Input placeholder={t('deploymentEnvironments.dialog.placeholders.context')} {...field} />
                                </FormControl>
                                <FormMessage />
                            </FormItem>
                        )}
                    />

                </div>

                <div className="mt-4 rounded-lg border border-border/50 px-3 py-3">
                    <div className="flex items-center justify-between gap-3">
                        <div className="space-y-1">
                            <FormLabel>{t('deploymentEnvironments.dialog.fields.namespaces')}</FormLabel>
                            <FormDescription>{t('deploymentEnvironments.dialog.hints.namespaces')}</FormDescription>
                        </div>
                        <Button type="button" variant="outline" size="sm" onClick={() => void onDiscoverNamespaces()} disabled={discoveringNamespaces}>
                            {discoveringNamespaces ? t('common.loading') : t('deploymentEnvironments.dialog.actions.discoverNamespaces')}
                        </Button>
                    </div>

                    <FormField
                        control={form.control}
                        name="namespaces"
                        render={({ field }) => (
                            <FormItem className="mt-3 space-y-3">
                                {[...new Set([...field.value, ...discoveredNamespaces])].length > 0 ? (
                                    <Combobox<string, true>
                                        multiple
                                        value={field.value}
                                        onValueChange={(value) => field.onChange(value)}
                                        itemToStringValue={(value) => value}
                                        itemToStringLabel={(value) => value}
                                    >
                                        <ComboboxChips ref={namespaceAnchor} className="w-full min-h-11 max-h-28 items-start overflow-y-auto">
                                            {field.value.map((namespace) => (
                                                <ComboboxChip key={namespace}>
                                                    {namespace}
                                                </ComboboxChip>
                                            ))}
                                        </ComboboxChips>
                                        <ComboboxContent container={dialogContentRef} anchor={namespaceAnchor} align="start" sideOffset={8} className="w-[min(40rem,calc(100vw-4rem))] max-w-[calc(100vw-4rem)]">
                                            <ComboboxEmpty>{t('deploymentEnvironments.dialog.empty.namespaceSearch')}</ComboboxEmpty>
                                            <ComboboxList className="max-h-[min(22rem,calc(100vh-14rem))] overscroll-contain">
                                                {[...new Set([...field.value, ...discoveredNamespaces])].map((namespace) => (
                                                    <ComboboxItem key={namespace} value={namespace}>
                                                        {namespace}
                                                    </ComboboxItem>
                                                ))}
                                            </ComboboxList>
                                        </ComboboxContent>
                                    </Combobox>
                                ) : (
                                    <div className="text-sm text-muted-foreground">{t('deploymentEnvironments.dialog.empty.namespaces')}</div>
                                )}
                                <FormMessage />
                            </FormItem>
                        )}
                    />
                </div>

                <div className="mt-4">
                    <FormField
                        control={form.control}
                        name="in_cluster"
                        render={({ field }) => (
                            <FormItem className="flex items-center justify-between rounded-lg border border-border/50 px-3 py-2.5">
                                <div className="space-y-1">
                                    <FormLabel>{t('deploymentEnvironments.dialog.fields.inCluster')}</FormLabel>
                                    <FormDescription>{t('deploymentEnvironments.dialog.hints.inCluster')}</FormDescription>
                                </div>
                                <FormControl>
                                    <Switch checked={field.value} onCheckedChange={field.onChange} />
                                </FormControl>
                            </FormItem>
                        )}
                    />
                </div>
            </div>

            <div className="rounded-lg border border-border/50 bg-card/80 p-4">
                <div className="mb-4 space-y-1">
                    <h3 className="text-sm font-semibold">{t('deploymentEnvironments.dialog.sections.authentication')}</h3>
                </div>

                <RuntimeCredentialField
                    form={form}
                    deploymentEnvironmentType="kubernetes"
                    credentials={credentials}
                    disabled={useInClusterAuth}
                />

            </div>
        </div>
    )
}

function preserveSelectedPortainerEndpoint(
    items: PortainerEndpointDiscoveryItem[],
    selectedEndpointId: string,
    selectedEndpointName: string,
): PortainerEndpointDiscoveryItem[] {
    const endpointId = parsePositiveInteger(selectedEndpointId)
    if (endpointId === null) {
        return items
    }

    const normalizedName = selectedEndpointName.trim()
    const fallbackName = `Endpoint ${endpointId}`
    const selectedName = normalizedName || fallbackName
    let hasSelectedEndpoint = false

    const normalizedItems = items.map((item) => {
        if (item.id !== endpointId) {
            return item
        }

        hasSelectedEndpoint = true
        if (!normalizedName || item.name === selectedName) {
            return item
        }

        return { ...item, name: selectedName }
    })

    if (hasSelectedEndpoint) {
        return normalizedItems
    }

    return [{ id: endpointId, name: selectedName }, ...normalizedItems]
}

function formatPortainerEndpointOption(endpoint: PortainerEndpointDiscoveryItem): string {
    return `${endpoint.name}(#${endpoint.id})`
}

function parsePositiveInteger(value: string): number | null {
    const normalized = value.trim()
    if (!/^\d+$/.test(normalized)) {
        return null
    }

    const parsed = Number(normalized)
    return Number.isSafeInteger(parsed) && parsed > 0 ? parsed : null
}

function validateRuntimeCredentialSelection(values: DeploymentEnvironmentFormValues): string | null {
    const hasCredential = Boolean(values.credential_id.trim())

    if (values.type === 'kubernetes' && !values.in_cluster && !hasCredential) {
        return 'deploymentEnvironments.dialog.errors.kubernetesCredentialRequired'
    }

    if (values.type === 'ssh' && !hasCredential) return 'ssh.credentialRequired'

    if (values.type === 'portainer' && !hasCredential) {
        return 'deploymentEnvironments.dialog.errors.portainerCredentialRequired'
    }

    return null
}

function RuntimeCredentialField({
    form,
    deploymentEnvironmentType,
    credentials,
    disabled = false,
}: {
    form: UseFormReturn<DeploymentEnvironmentFormValues>
    deploymentEnvironmentType: DeploymentEnvironmentType
    credentials: ApiCredential[]
    disabled?: boolean
}) {
    const { t } = useTranslation()
    const compatibleCredentials = credentials.filter((credential) =>
        credentialTypeMatchesRuntime(credential.type, deploymentEnvironmentType),
    )

    return (
        <FormField
            control={form.control}
            name="credential_id"
            render={({ field }) => (
                <FormItem>
                    <FormLabel>{t('deploymentEnvironments.dialog.fields.credential')}</FormLabel>
                    <Select value={field.value || "none"} onValueChange={(value) => field.onChange(value === "none" ? "" : value)} disabled={disabled}>
                        <FormControl>
                            <SelectTrigger>
                                <SelectValue placeholder={t('deploymentEnvironments.dialog.placeholders.credential')} />
                            </SelectTrigger>
                        </FormControl>
                        <SelectContent>
                            <SelectItem value="none">{t('deploymentEnvironments.dialog.fields.noCredential')}</SelectItem>
                            {compatibleCredentials.map((credential) => (
                                <SelectItem key={credential.id} value={String(credential.id)}>
                                    {credential.name}
                                </SelectItem>
                            ))}
                        </SelectContent>
                    </Select>
                    <FormDescription>{t('deploymentEnvironments.dialog.hints.credential')}</FormDescription>
                    <FormMessage />
                </FormItem>
            )}
        />
    )
}


function credentialTypeMatchesRuntime(type: ApiCredential['type'], deploymentEnvironmentType: DeploymentEnvironmentType): boolean {
    if (deploymentEnvironmentType === 'docker') {
        return type === 'docker_runtime'
    }
    if (deploymentEnvironmentType === 'podman') {
        return type === 'podman_runtime' || type === 'docker_runtime'
    }
    if (deploymentEnvironmentType === 'kubernetes') {
        return type === 'kubernetes_runtime'
    }
    if (deploymentEnvironmentType === 'portainer') {
        return type === 'portainer_runtime'
    }
    return false
}


function getStringValue(value: unknown): string {
    return typeof value === 'string' ? value : ''
}

function getArrayStringValues(value: unknown): string[] {
    return Array.isArray(value)
        ? value.filter((item): item is string => typeof item === 'string' && item.trim().length > 0)
        : []
}

function stringifyInteger(value: unknown): string {
    return typeof value === 'number' && Number.isInteger(value) ? String(value) : ''
}
