import type { CredentialType } from "@/api/types"

export const TRACKER_CREDENTIAL_TYPES: CredentialType[] = [
    "github", "github_enterprise", "gitlab", "gitea", "forgejo", "gitee", "gitcode", "cnb", "helm", "docker",
]
export const RUNTIME_CREDENTIAL_TYPES: CredentialType[] = [
    "docker_runtime", "podman_runtime", "kubernetes_runtime", "portainer_runtime",
]
export const ALL_CREDENTIAL_TYPES: CredentialType[] = [...TRACKER_CREDENTIAL_TYPES, ...RUNTIME_CREDENTIAL_TYPES, "ssh"]

type Translate = (key: string) => string

export function getCredentialTypeLabel(t: Translate, type: CredentialType): string {
    return type === 'ssh' ? 'SSH' : t(`credential.types.${type}`)
}
