import { render } from "@testing-library/react"
import { describe, expect, it } from "vitest"
import { SourceIcon } from "@/components/common/SourceIcon"
import { REPO_PREFERRED_SOURCE_TYPES } from "@/components/trackers/trackerDialogHelpers"

describe("SourceIcon", () => {
    it("renders a distinct local, decorative logo for every Git source", () => {
        const { container } = render(<>{REPO_PREFERRED_SOURCE_TYPES.map(type => <SourceIcon key={type} type={type} className="size-3" />)}</>)
        const logos = Array.from(container.querySelectorAll('svg[aria-hidden="true"].size-3'))
        const paths = logos.map(logo => logo.querySelector("path")?.getAttribute("d"))
        expect(new Set(paths.filter(Boolean)).size).toBe(REPO_PREFERRED_SOURCE_TYPES.length)
    })

    it("keeps the container, Helm and unknown icons distinct", () => {
        const { container } = render(<><SourceIcon type="container" /><SourceIcon type="helm" /><SourceIcon type={null} /></>)
        const icons = Array.from(container.querySelectorAll('svg[aria-hidden="true"]'))
        expect(new Set(icons.map(icon => icon.innerHTML)).size).toBe(3)
    })
})
