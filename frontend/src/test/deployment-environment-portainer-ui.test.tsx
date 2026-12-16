import { fireEvent, render, screen, waitFor } from "@testing-library/react"
import { beforeAll, beforeEach, describe, expect, it, vi } from "vitest"

import type { DeploymentEnvironment } from "@/api/types"
import { DeploymentEnvironmentDialog } from "@/components/deployment-environments/DeploymentEnvironmentDialog"
import { DeploymentEnvironmentList } from "@/components/deployment-environments/DeploymentEnvironmentList"
import { api } from "@/api/client"
import { toast } from "sonner"

vi.mock("sonner", () => ({
    toast: {
        success: vi.fn(),
        error: vi.fn(),
    },
}))

vi.mock("@/api/client", () => ({
    api: {
        createDeploymentEnvironment: vi.fn(),
        updateDeploymentEnvironment: vi.fn(),
        discoverKubernetesNamespaces: vi.fn(),
        discoverPortainerEndpoints: vi.fn(),
        getCredentials: vi.fn(),
    },
}))

vi.mock("react-i18next", () => ({
    useTranslation: () => ({
        t: (key: string) => key,
    }),
}))

function portainerConnection(): DeploymentEnvironment {
    return {
        id: 1, name: "portainer-prod", type: "portainer", enabled: true,
        config: { base_url: "https://portainer.example.com", endpoint_id: 12, endpoint_name: "edge" },
        credential_id: 7, credential_name: "portainer-credential",
        secrets: {}, endpoint: null, description: "Production Portainer",
    }
}

function renderDialog(connection: DeploymentEnvironment | null) {
    render(<DeploymentEnvironmentDialog open onOpenChange={vi.fn()} deploymentEnvironment={connection} onSuccess={vi.fn()} />)
}

function startConnection(type: "Kubernetes" | "Portainer") {
    renderDialog(null)
    fireEvent.change(screen.getByPlaceholderText("deploymentEnvironments.dialog.placeholders.name"), {
        target: { value: type === "Kubernetes" ? "k3s" : "portainer" },
    })
    fireEvent.click(screen.getByRole("combobox", { name: "deploymentEnvironments.dialog.fields.type" }))
    fireEvent.click(screen.getByRole("option", { name: type }))
    if (type === "Portainer") {
        fireEvent.change(screen.getByPlaceholderText("deploymentEnvironments.dialog.placeholders.baseUrl"), {
            target: { value: "https://portainer.example.com" },
        })
    }
}

describe("Portainer and Kubernetes deployment environments", () => {
    beforeAll(() => {
        class ResizeObserverMock {
            observe() {}
            unobserve() {}
            disconnect() {}
        }

        vi.stubGlobal("ResizeObserver", ResizeObserverMock)
        Element.prototype.scrollIntoView = vi.fn()
    })

    beforeEach(() => {
        vi.clearAllMocks()
        vi.mocked(api.getCredentials).mockResolvedValue({ items: [], total: 0 })
        vi.mocked(api.createDeploymentEnvironment).mockResolvedValue({ message: "created", id: 1 })
    })

    it("renders dedicated Portainer edit fields without Docker runtime inputs", async () => {
        renderDialog(portainerConnection())
        await waitFor(() => expect(api.getCredentials).toHaveBeenCalled())

        expect(screen.getByDisplayValue("https://portainer.example.com")).toBeInTheDocument()
        expect(screen.getByRole("combobox", { name: "deploymentEnvironments.dialog.fields.endpointName" })).toHaveTextContent("edge(#12)")
        expect(screen.getByText("deploymentEnvironments.dialog.fields.noCredential")).toBeInTheDocument()
        expect(screen.queryByPlaceholderText("deploymentEnvironments.dialog.placeholders.apiKey")).not.toBeInTheDocument()
        expect(screen.queryByPlaceholderText("unix:///var/run/docker.sock")).not.toBeInTheDocument()
        expect(screen.queryByPlaceholderText("unix:///var/run/docker.sock or tcp://host:2376")).not.toBeInTheDocument()
        expect(screen.queryByText("deploymentEnvironments.dialog.fields.username")).not.toBeInTheDocument()
    })

    it("renders Portainer list rows with base url and endpoint summary", () => {
        render(
            <DeploymentEnvironmentList
                deploymentEnvironments={[portainerConnection()]}
                loading={false}
                onEdit={vi.fn()}
                onDelete={vi.fn()}
            />,
        )

        expect(screen.getByText("https://portainer.example.com")).toBeInTheDocument()
        expect(screen.getByText("edge(#12)")).toBeInTheDocument()
        expect(screen.getByText("credential")).toBeInTheDocument()
        expect(screen.getByText("portainer-credential")).toBeInTheDocument()
    })

    it("refreshes and persists the current Portainer endpoint name when discovering in edit mode", async () => {
        vi.mocked(api.discoverPortainerEndpoints).mockResolvedValue({
            items: [
                { id: 12, name: "storage" },
                { id: 13, name: "edge" },
            ],
        })
        vi.mocked(api.updateDeploymentEnvironment).mockResolvedValue({ message: "updated", updated_at: "2026-06-13T00:00:00" })

        renderDialog(portainerConnection())
        await waitFor(() => expect(api.getCredentials).toHaveBeenCalled())
        expect(screen.getByRole("combobox", { name: "deploymentEnvironments.dialog.fields.endpointName" })).toHaveTextContent("edge(#12)")

        fireEvent.click(screen.getByRole("button", { name: "deploymentEnvironments.dialog.actions.discoverPortainerEndpoints" }))
        await waitFor(() => expect(api.discoverPortainerEndpoints).toHaveBeenCalled())
        expect(screen.getByRole("combobox", { name: "deploymentEnvironments.dialog.fields.endpointName" })).toHaveTextContent("storage(#12)")

        fireEvent.click(screen.getByRole("button", { name: "common.save" }))
        await waitFor(() => expect(api.updateDeploymentEnvironment).toHaveBeenCalled())

        expect(vi.mocked(api.updateDeploymentEnvironment).mock.calls[0][1]).toMatchObject({
            type: "portainer",
            credential_id: 7,
            config: {
                base_url: "https://portainer.example.com",
                endpoint_id: 12,
                endpoint_name: "storage",
            },
        })
    })

    it("discovers Kubernetes namespaces with the selected credential without saving them all", async () => {
        vi.mocked(api.getCredentials).mockResolvedValue({
            items: [
                {
                    id: 7,
                    name: "k3s-credential",
                    type: "kubernetes_runtime",
                    token: "",
                    secrets: { kubeconfig: "********" },
                    secret_keys: ["kubeconfig"],
                    description: null,
                    created_at: "2026-05-03T00:00:00",
                },
            ],
            total: 1,
        })
        vi.mocked(api.discoverKubernetesNamespaces).mockResolvedValue({ items: ["default", "apps"] })

        startConnection("Kubernetes")
        fireEvent.click(screen.getByRole("combobox", { name: "deploymentEnvironments.dialog.fields.credential" }))
        await waitFor(() => expect(screen.getByRole("option", { name: "k3s-credential" })).toBeInTheDocument())
        fireEvent.click(screen.getByRole("option", { name: "k3s-credential" }))

        fireEvent.click(screen.getByRole("button", { name: "deploymentEnvironments.dialog.actions.discoverNamespaces" }))
        await waitFor(() => expect(api.discoverKubernetesNamespaces).toHaveBeenCalled())

        expect(vi.mocked(api.discoverKubernetesNamespaces).mock.calls[0][0]).toMatchObject({
            type: "kubernetes",
            credential_id: 7,
            secrets: {},
        })

        fireEvent.click(screen.getByRole("button", { name: "common.save" }))
        await waitFor(() => expect(api.createDeploymentEnvironment).toHaveBeenCalled())
        expect(vi.mocked(api.createDeploymentEnvironment).mock.calls[0][0].config).not.toHaveProperty("namespaces")
    })

    it("requires a Kubernetes credential unless in-cluster config is enabled", async () => {
        startConnection("Kubernetes")

        fireEvent.click(screen.getByRole("button", { name: "common.save" }))

        await waitFor(() => expect(toast.error).toHaveBeenCalledWith("deploymentEnvironments.dialog.errors.kubernetesCredentialRequired"))
        expect(api.createDeploymentEnvironment).not.toHaveBeenCalled()
    })

    it("allows Kubernetes save without credentials when in-cluster config is enabled", async () => {
        startConnection("Kubernetes")
        fireEvent.click(screen.getByRole("switch", { name: "deploymentEnvironments.dialog.fields.inCluster" }))

        await waitFor(() => expect(screen.getByRole("combobox", { name: "deploymentEnvironments.dialog.fields.credential" })).toBeDisabled())

        fireEvent.click(screen.getByRole("button", { name: "common.save" }))
        await waitFor(() => expect(api.createDeploymentEnvironment).toHaveBeenCalled())

        expect(vi.mocked(api.createDeploymentEnvironment).mock.calls[0][0]).toMatchObject({
            type: "kubernetes",
            credential_id: null,
            config: { in_cluster: true },
            secrets: {},
        })
    })

    it("requires a Portainer credential before saving", async () => {
        startConnection("Portainer")

        fireEvent.click(screen.getByRole("button", { name: "common.save" }))

        await waitFor(() => expect(toast.error).toHaveBeenCalledWith("deploymentEnvironments.dialog.errors.portainerCredentialRequired"))
        expect(api.createDeploymentEnvironment).not.toHaveBeenCalled()
    })

    it("discovers Portainer endpoints and saves the selected endpoint id", async () => {
        vi.mocked(api.getCredentials).mockResolvedValue({
            items: [
                {
                    id: 7,
                    name: "portainer-credential",
                    type: "portainer_runtime",
                    token: "",
                    secrets: { api_key: "********" },
                    secret_keys: ["api_key"],
                    description: null,
                    created_at: "2026-05-03T00:00:00",
                },
            ],
            total: 1,
        })
        vi.mocked(api.discoverPortainerEndpoints).mockResolvedValue({
            items: [
                { id: 2, name: "prod-docker", type: "docker", status: "up" },
                { id: 4, name: "staging" },
            ],
        })
        startConnection("Portainer")
        fireEvent.click(screen.getByRole("combobox", { name: "deploymentEnvironments.dialog.fields.credential" }))
        await waitFor(() => expect(screen.getByRole("option", { name: "portainer-credential" })).toBeInTheDocument())
        fireEvent.click(screen.getByRole("option", { name: "portainer-credential" }))

        fireEvent.click(screen.getByRole("button", { name: "deploymentEnvironments.dialog.actions.discoverPortainerEndpoints" }))
        await waitFor(() => expect(api.discoverPortainerEndpoints).toHaveBeenCalled())
        expect(vi.mocked(api.discoverPortainerEndpoints).mock.calls[0][0]).toMatchObject({
            type: "portainer",
            credential_id: 7,
            config: {
                base_url: "https://portainer.example.com",
            },
            secrets: {},
        })

        fireEvent.click(screen.getByRole("combobox", { name: "deploymentEnvironments.dialog.fields.endpointName" }))
        await waitFor(() => expect(screen.getByRole("option", { name: "prod-docker(#2)" })).toBeInTheDocument())
        fireEvent.click(screen.getByRole("option", { name: "prod-docker(#2)" }))

        fireEvent.click(screen.getByRole("button", { name: "common.save" }))
        await waitFor(() => expect(api.createDeploymentEnvironment).toHaveBeenCalled())

        expect(vi.mocked(api.createDeploymentEnvironment).mock.calls[0][0]).toMatchObject({
            type: "portainer",
            credential_id: 7,
            config: {
                base_url: "https://portainer.example.com",
                endpoint_id: 2,
                endpoint_name: "prod-docker",
            },
            secrets: {},
        })
    })

})
