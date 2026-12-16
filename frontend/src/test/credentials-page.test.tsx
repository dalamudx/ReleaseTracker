import { describe, it, expect, vi } from "vitest"
import { fireEvent, render, screen, waitFor } from "@testing-library/react"
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import CredentialsPage from "@/pages/Credentials"
import { CredentialDialog } from "@/components/credentials/CredentialDialog"
import type { ApiCredential } from "@/api/types"

const create = vi.fn()
const update = vi.fn()

vi.mock("react-i18next", async (importOriginal) => ({
  ...await importOriginal<typeof import("react-i18next")>(),
  ...await import("./i18n-mock"),
}))

const mockCredentials: ApiCredential[] = [
  {
    id: 1,
    name: "github-pat",
    type: "github",
    token: "ghp_xxxx",
    description: "GitHub source access",
    created_at: "2026-09-20T10:00:00Z",
  },
  {
    id: 2,
    name: "k8s-cluster-token",
    type: "kubernetes_runtime",
    token: "ey...",
    description: "Production cluster",
    created_at: "2026-09-19T10:00:00Z",
    deployment_environments_count: 3,
  },
  {
    id: 3,
    name: "bastion-ssh",
    type: "ssh",
    token: "",
    description: "Jump host SSH key",
    created_at: "2026-09-18T10:00:00Z",
  },
]

vi.mock("@/hooks/queries", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/hooks/queries")>()
  return {
    ...actual,
    useRepositoryDirectory: () => ({ data: { items: [], addresses: [] } }),
    useCredentials: vi.fn(() => ({
      data: { items: mockCredentials, total: 3 },
      isLoading: false,
      isFetching: false,
    })),
    useDeleteCredential: () => ({ mutateAsync: vi.fn() }),
    useCreateCredential: () => ({ mutateAsync: create }),
    useUpdateCredential: () => ({ mutateAsync: update }),
    queryKeys: {
      ...actual.queryKeys,
      credentials: () => ["credentials"],
    },
  }
})

vi.mock("@/hooks/use-page-size", () => ({
  usePageSize: () => [20, vi.fn()],
}))

describe("GitHub Enterprise credentials", () => {
  it("requires a dedicated HTTPS origin and token and submits secrets.instance", async () => {
    vi.stubGlobal("ResizeObserver", class { observe = vi.fn(); unobserve = vi.fn(); disconnect = vi.fn() })
    try {
      render(<CredentialDialog open onOpenChange={vi.fn()} />)
      fireEvent.change(screen.getByLabelText("credential.fields.name"), { target: { value: "enterprise" } })
      fireEvent.click(screen.getByRole("combobox", { name: "credential.fields.type" }))
      fireEvent.click(await screen.findByRole("option", { name: "credential.types.github_enterprise" }))
      const save = screen.getByRole("button", { name: "credential.save" })
      fireEvent.click(save)
      expect(await screen.findByText("credential.fields.enterpriseInstanceRequired")).toBeVisible()
      const instance = "https://example.test:8443"
      fireEvent.change(screen.getByLabelText("tracker.fields.instanceUrl"), { target: { value: instance } })
      fireEvent.click(save)
      expect(await screen.findByText("credential.fields.enterpriseTokenRequired")).toBeVisible()
      fireEvent.change(screen.getByLabelText("credential.fields.token"), { target: { value: "example-token" } })
      fireEvent.click(save)
      await waitFor(() => expect(create).toHaveBeenCalledWith(expect.objectContaining({
        type: "github_enterprise", token: "example-token", secrets: { instance },
      })))
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it("can edit the description without replacing a saved instance or token", async () => {
    const credential = { ...mockCredentials[0], type: "github_enterprise" as const, secrets: { instance: "https://example.test" } }
    render(<CredentialDialog open onOpenChange={vi.fn()} credential={credential} />)
    fireEvent.change(screen.getByDisplayValue("https://example.test"), { target: { value: "" } })
    fireEvent.click(screen.getByRole("button", { name: "credential.save" }))
    await waitFor(() => expect(update).toHaveBeenCalledWith({
      id: 1, data: { type: "github_enterprise", description: credential.description },
    }))
  })
})

describe("CredentialsPage Visual & Filter Enhancements", () => {
  it("renders all category and type filter controls with summary and add button", () => {
    const queryClient = new QueryClient()
    render(
      <QueryClientProvider client={queryClient}>
        <CredentialsPage />
      </QueryClientProvider>
    )

    // 搜索输入框
    expect(screen.getByPlaceholderText("credentials.searchPlaceholder")).toBeInTheDocument()
    expect(screen.getByRole("combobox", { name: "credentials.filters.categoryLabel" })).toBeInTheDocument()
    expect(screen.getByRole("combobox", { name: "credentials.filters.typeLabel" })).toBeInTheDocument()
    expect(screen.getByText("credentials.filters.totalCount:3")).toBeInTheDocument()
    expect(screen.getByRole("button", { name: "credentials.addNew" })).toBeInTheDocument()
    expect(screen.getByTitle("common.refresh")).toBeInTheDocument()
    expect(screen.getByText("credentials.table.references")).toBeInTheDocument()
    expect(screen.queryByText("credentials.references.deploymentEnvironments")).not.toBeInTheDocument()
    expect(screen.getByText("github-pat")).toBeInTheDocument()
    expect(screen.queryByText("credentials.filters.categoryTracker")).not.toBeInTheDocument()
    expect(screen.queryByText("credentials.filters.categorySsh")).not.toBeInTheDocument()
    expect(screen.getByText("k8s-cluster-token")).toBeInTheDocument()
    expect(screen.getByLabelText("credentials.references.deploymentEnvironments: 3")).toHaveTextContent("3")
    expect(screen.getByText("bastion-ssh")).toBeInTheDocument()
    for (const label of ["credential.types.github", "credential.types.kubernetes_runtime", "SSH"]) {
      const badges = screen.getAllByText(label)
      expect(badges).toHaveLength(2)
      for (const badge of badges) expect(badge.querySelector('svg[aria-hidden="true"]')).toBeInTheDocument()
    }
  })

})
