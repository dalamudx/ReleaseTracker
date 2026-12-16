import { render, screen, within } from "@testing-library/react"
import { describe, expect, it } from "vitest"
import ReleaseNotesBody from "@/components/dashboard/ReleaseNotesModal"

const release = {
    tracker_name: "Termix", name: "Termix v26.12.1", version: "26.12.1", tag_name: "v26.12.1",
    published_at: null, prerelease: false, url: "https://github.com/Termix-SSH/Termix/releases/tag/v26.12.1",
}

describe("Release notes Markdown", () => {
    it("keeps GitHub Enterprise references, backports and alerts on the release origin", () => {
        const origin = "https://git.example.test:8443"
        const repo = `${origin}/team/app`
        const body = `> [!NOTE]\n> Fix #1\n\n(#2 by @ada) backported by @lee in ${repo}/pull/3`
        render(<ReleaseNotesBody release={{ ...release, tracker_type: "github", url: `${repo}/releases/tag/v1`, body }} />)
        expect(within(screen.getByRole("complementary")).getByRole("link")).toHaveAttribute("href", `${repo}/issues/1`)
        expect(screen.getByRole("link", { name: "#2" })).toHaveAttribute("href", `${repo}/pull/2`)
        expect(screen.getByRole("link", { name: "@ada" })).toHaveAttribute("href", `${origin}/ada`)
        expect(screen.getByRole("link", { name: "#3" })).toHaveAttribute("href", `${repo}/pull/3`)
    })

    it.each([
        ["forgejo", "https://codeberg.org/team/app", "/releases/tag/v1", "#21", "pulls", "commit", "https://codeberg.org/ada"],
        ["forgejo", "https://forge.example.test/git/team/app", "/src/tag/v1", "#21", "pulls", "commit", "https://forge.example.test/git/ada"],
        ["gitee", "https://gitee.com/team/app", "/tree/v1", "#ICK440", "pulls", "commit", "https://gitee.com/ada"],
        ["gitcode", "https://gitcode.com/team/app", "/releases/tag/v1", "#21", "merge_requests", "commits/detail", "https://gitcode.com/ada"],
        ["cnb", "https://cnb.cool/team/sub/app/-", "/tree/v1", "#21", "pulls", "commit", "https://cnb.cool/users/ada"],
    ] as const)("resolves %s references for %s", (tracker_type, repo, suffix, issue, pulls, commit, user) => {
        const body = `${issue} !42 abcdef123 @ada`
        render(<ReleaseNotesBody release={{ ...release, tracker_type, url: repo + suffix, body }} />)
        expect(screen.getByRole("link", { name: issue })).toHaveAttribute("href", `${repo}/issues/${issue.slice(1)}`)
        expect(screen.getByRole("link", { name: "!42" })).toHaveAttribute("href", `${repo}/${pulls}/42`)
        expect(screen.getByRole("link", { name: "abcdef1" })).toHaveAttribute("href", `${repo}/${commit}/abcdef123`)
        expect(screen.getByRole("link", { name: "@ada" })).toHaveAttribute("href", user)
    })

    it("does not infer a fixed provider on a different host", () => {
        render(<ReleaseNotesBody release={{ ...release, tracker_type: "gitcode", body: "@ada !42 #21 abcdef123" }} />)
        expect(screen.queryByRole("link")).toBeNull()
    })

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
