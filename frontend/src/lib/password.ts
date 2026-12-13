export function validPasswordLength(password: string) {
    return Array.from(password).length >= 8 && new TextEncoder().encode(password).length <= 72
}
