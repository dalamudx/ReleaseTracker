import { describe, expect, it } from "vitest"
import type { RepositoryDirectory } from "@/api/types"
import { addressOptions, credentialAddress, normalizeAddress, resolveGitLocation } from "@/components/credentials/repositoryAddresses"

const instance = "https://git.example.org:8443/team"
const registry = "registry.example.org:5000"
const directory: RepositoryDirectory = {
    items: [{ id: 1, type: "gitlab", name: "team-reader", instance, registry }],
    addresses: [
        { type: "gitlab", address: instance, count: 2 },
        { type: "gitlab", address: "https://gitlab.com", count: 3 },
        { type: "gitea", address: "https://git.example.org:8443", count: 1 },
    ],
}

describe("repository addresses", () => {
    it("combines configured, known and built-in addresses without listing a host twice", () => {
        expect(addressOptions("gitlab", directory)).toEqual([
            { address: "https://gitlab.com", official: true, names: [], count: 3 },
            { address: instance, official: false, names: ["team-reader"], count: 2 },
        ])
        expect(addressOptions("container", directory).filter(item => item.names.length).map(item => item.address)).toEqual([registry])
        expect(credentialAddress("container", { ...directory.items[0], registry: undefined })).toBeUndefined()
    })

    it("uses the longest known base path and does not guess the type of a new host", () => {
        expect(resolveGitLocation(`${instance}/group/subgroup/app.git`, "github", "", directory)).toEqual({
            type: "gitlab", location: { instance, path: "group/subgroup/app" },
        })
        expect(resolveGitLocation("git@unknown.test:owner/repo.git", "forgejo", "", directory)).toEqual({
            type: "forgejo", location: { instance: "https://unknown.test", path: "owner/repo" },
        })
        expect(resolveGitLocation("https://git.example.org:8443/team2/app", "github", "", directory)?.type).toBe("gitea")
        const custom = `${instance}/custom`
        expect(resolveGitLocation(`${custom}/org/app.git`, "gitlab", custom, directory)).toEqual({
            type: "gitlab", location: { instance: custom, path: "org/app" },
        })
    })

    it("keeps paths and non-default ports, adds HTTPS and rejects invalid bases", () => {
        expect(normalizeAddress("gitlab", " GIT.example.org:8443/team/ ")).toBe(instance)
        expect(normalizeAddress("helm", "CHARTS.example.org:443/team/")).toBe("https://charts.example.org/team")
        expect(normalizeAddress("container", "https://registry.example.org:5000/")).toBe(registry)
        expect(normalizeAddress("github", "git.example.org/sub")).toBeNull()
        expect(normalizeAddress("container", "registry.example.org/app")).toBeNull()
        for (const bad of ["https://user@example.org", "https://example.org?query", "https://example.org:0", "https://example.org/a/../b"]) {
            expect(normalizeAddress("gitlab", bad)).toBeNull()
        }
    })
})
