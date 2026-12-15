import { render, screen, within } from "@testing-library/react"
import { describe, expect, it } from "vitest"
import ReleaseNotesBody from "@/components/dashboard/ReleaseNotesModal"

const release = {
    tracker_name: "Termix", name: "Termix v26.12.1", version: "26.12.1", tag_name: "v26.12.1",
    published_at: null, prerelease: false, url: "https://github.com/Termix-SSH/Termix/releases/tag/v26.12.1",
}

describe("Release notes Markdown", () => {
    it.each(["Note", "Tip", "Important", "Warning", "Caution"])("renders GitHub %s blocks with formatted content", title => {
        const body = `> [!${title.toUpperCase()}]\r\n> **Read** [more](https://example.org/)\r\n>\r\n> - #2081`
        render(<ReleaseNotesBody release={{ ...release, body }} />)
        const alert = within(screen.getByRole("complementary"))
        expect(alert.getByText(title)).toBeVisible()
        expect(alert.getByText("Read").tagName).toBe("STRONG")
        expect(alert.getByRole("link", { name: "more" })).toHaveAttribute("href", "https://example.org/")
        expect(alert.getByRole("link", { name: "#2081" })).toHaveAttribute("href", "https://github.com/Termix-SSH/Termix/issues/2081")
    })

    it("keeps quotes, code, existing links and other inline text intact", () => {
        const body = "> [!TIP] inline\n\n> [!OTHER]\n> quote\n\n`#12` [#13](https://example.org/) word#14\n\n```\n> [!TIP]\n> #15\n```\n\n<script>bad()</script>"
        const { container } = render(<ReleaseNotesBody release={{ ...release, body }} />)
        expect(container.querySelectorAll("blockquote")).toHaveLength(2)
        expect(container.querySelector("aside, script")).toBeNull()
        expect(screen.getAllByRole("link")).toHaveLength(1)
        expect(screen.getByRole("link")).toHaveAttribute("href", "https://example.org/")
    })

    it("keeps GitLab merge request links separate from GitHub syntax", () => {
        render(<ReleaseNotesBody release={{ ...release, url: "https://gitlab.com/acme/app/-/releases/v1", body: "> [!TIP]\n> #12 !42" }} />)
        expect(screen.queryByRole("complementary")).toBeNull()
        expect(screen.getByRole("link")).toHaveAttribute("href", "https://gitlab.com/acme/app/-/merge_requests/42")
    })
})
