import { isAxiosError } from "axios"

export function isAccessDenied(error: unknown): boolean {
    const status = isAxiosError(error) ? error.response?.status : undefined
    return status === 401 || status === 403
}

export function retryQuery(failures: number, error: Error): boolean {
    return failures < 1 && !isAccessDenied(error)
}

export function pollWhileAllowed(interval: number) {
    return ({ state }: { state: { error: unknown } }) => isAccessDenied(state.error) ? false : interval
}
