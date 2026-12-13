import { useCallback, useEffect, useState } from "react"

export function usePagedSearch() {
    const [page, setPage] = useState(1)
    const [search, setInput] = useState("")
    const [debouncedSearch, setDebouncedSearch] = useState("")
    const term = search.trim()

    const setSearch = useCallback((value: string) => {
        setInput(value)
        if (!value.trim()) {
            setDebouncedSearch("")
            setPage(1)
        }
    }, [])

    useEffect(() => {
        if (term === debouncedSearch) return
        // Commit both together so typing on page N never fetches page 1 of the old query.
        const timer = window.setTimeout(() => {
            setDebouncedSearch(term)
            setPage(1)
        }, 300)
        return () => window.clearTimeout(timer)
    }, [term, debouncedSearch])

    return { page, setPage, search, setSearch, debouncedSearch, searchPending: term !== debouncedSearch }
}
