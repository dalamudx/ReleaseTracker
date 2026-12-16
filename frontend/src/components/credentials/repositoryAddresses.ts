import type { CredentialType, RepositoryDirectory, RepositoryOption, TrackerChannelType } from "@/api/types"
import { defaultGitInstance, detectGitType, FORGEJO_INSTANCES, gitUrl, parseGitLocation } from "@/components/trackers/trackerDialogHelpers"

const registries = ["docker.io", "ghcr.io", "registry.gitlab.com", "quay.io", "registry.k8s.io"]
const instances = ["github", "gitlab", "gitea", "forgejo"] as const

export function addressType(type: CredentialType): TrackerChannelType | undefined {
    switch (type) {
        case "docker": return "container"
        case "github_enterprise": return "github"
        case "gitlab": case "gitea": case "forgejo": case "helm": return type
    }
}

export function addressField(type: TrackerChannelType) {
    if (type === "container") return "registry"
    if (type === "helm") return "repo"
    if (instances.some(kind => kind === type)) return "instance"
}

export function defaultAddress(type: TrackerChannelType) {
    if (type === "github") return "https://github.com"
    if (type === "container") return registries[0]
    return defaultGitInstance(type)
}

export function normalizeAddress(type: TrackerChannelType, raw: string) {
    const input = raw.trim()
    if (!input || /[?#@\\\s]/.test(input) || /\/\.{1,2}(?:\/|$)/.test(input)) return null
    const full = input.includes("://") ? input : `https://${input}`
    const url = URL.parse(full)
    if (!url || !/^https?:$/.test(url.protocol) || url.port === "0" || /:\/?$/.test(input)) return null
    if (type === "container") {
        if (url.protocol !== "https:" || url.pathname !== "/") return null
        return url.host + (/:443\/?$/.test(input) ? ":443" : "")
    }
    if (type === "github" && (url.protocol !== "https:" || url.pathname !== "/")) return null
    return url.origin + url.pathname.replace(/\/+$/, "")
}

export function credentialAddress(type: TrackerChannelType, item: RepositoryOption) {
    if (type === "container" && item.type !== "docker") {
        if (item.type === "github") return "ghcr.io"
        if (item.type === "gitlab") return item.registry ?? (item.instance ? undefined : "registry.gitlab.com")
    }
    if (item.type === "github") return "https://github.com"
    return item.instance
}

export function addressOptions(type: TrackerChannelType, directory?: RepositoryDirectory) {
    const options = new Map<string, { address: string; official: boolean; count: number; names: string[] }>()
    function add(address: string) {
        let entry = options.get(address)
        if (!entry) {
            entry = { address, official: false, count: 0, names: [] }
            options.set(address, entry)
        }
        return entry
    }
    const builtins = type === "container" ? registries : type === "forgejo" ? FORGEJO_INSTANCES : [defaultAddress(type)]
    for (const value of builtins) if (value) add(value).official = true
    for (const item of directory?.items ?? []) {
        if (addressType(item.type) !== type && !(item.type === "github" && type === "github") &&
            !(type === "container" && (item.type === "github" || item.type === "gitlab"))) continue
        const address = credentialAddress(type, item)
        if (address) add(address).names.push(item.name)
    }
    for (const source of directory?.addresses ?? []) {
        if (type === source.type) add(source.address).count += source.count
    }
    return [...options.values()]
}

export function resolveGitLocation(raw: string, current: TrackerChannelType, instance?: string, directory?: RepositoryDirectory) {
    const url = gitUrl(raw)
    let type = detectGitType(raw, current)
    if (url) {
        const path = url.origin + url.pathname
        const configured = instance && normalizeAddress(current, instance)
        const candidates = instances.flatMap(kind => addressOptions(kind, directory)
            .filter(({ address }) => path.startsWith(address + "/"))
            .map(({ address }) => ({ kind, address })))
        const longest = Math.max(...candidates.map(c => c.address.length))
        const matches = candidates.filter(c => c.address.length === longest)
        if (configured && type === current && configured.length >= longest && path.startsWith(configured + "/")) {
            instance = configured
        } else if (matches.length === 1 && detectGitType(raw, matches[0].kind) === matches[0].kind) {
            type = matches[0].kind
            instance = matches[0].address
        }
    }
    const location = parseGitLocation(type, raw, instance)
    return location && { type, location }
}
