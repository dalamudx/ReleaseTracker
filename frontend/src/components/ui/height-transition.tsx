import { useLayoutEffect, useRef, type ReactNode } from "react"

export function HeightTransition({ children, className }: { children: ReactNode; className: string }) {
    const container = useRef<HTMLDivElement>(null)
    const content = useRef<HTMLDivElement>(null)

    useLayoutEffect(() => {
        const outer = container.current
        const inner = content.current
        if (!outer || !inner || typeof ResizeObserver === "undefined") return
        // The first measurement starts at natural height; later changes can interrupt each other.
        const observer = new ResizeObserver(() => {
            outer.style.height = `${inner.offsetHeight}px`
        })
        observer.observe(inner, { box: "border-box" })
        return () => observer.disconnect()
    }, [])

    return (
        <div ref={container} className="height-transition">
            <div ref={content} className={className}>{children}</div>
        </div>
    )
}
