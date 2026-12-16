
import type { ProfileChange, User } from "@/api/types"

export type AuthUser = User

export interface LoginData {
    username: string
    password: string
}

export interface SetupData {
    setup_code: string
    password: string
}

export interface AuthContextType {
    user: AuthUser | null
    isLoading: boolean
    login: (data: LoginData) => Promise<void>
    setup: (data: SetupData) => Promise<void>
    updateProfile: (data: ProfileChange) => Promise<void>
    logout: () => void
    isAuthenticated: boolean
}
