import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import './index.css'
import { i18nReady } from './i18n/config'
import { RouterProvider } from 'react-router/dom'
import createAppRouter from './router'

import { AuthProvider } from '@/providers/AuthProvider'
import { retryQuery } from '@/lib/query-policy'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'

// Create the global QueryClient instance and configure default behavior
const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      retry: retryQuery,
      // When components remount, refetch only if data exceeds staleTime
      refetchOnMount: true,
      // When the window regains focus, refresh in the background only if data exceeds staleTime
      refetchOnWindowFocus: true,
      // Automatically refetch when the network reconnects
      refetchOnReconnect: true,
    },
  },
})

// Render after the active dictionary arrives so the first paint is already translated.
void i18nReady.then(() => {
  const router = createAppRouter()
  createRoot(document.getElementById('root')!).render(
    <StrictMode>
      <QueryClientProvider client={queryClient}>
        <AuthProvider>
          <RouterProvider router={router} />
        </AuthProvider>
      </QueryClientProvider>
    </StrictMode>,
  )
})
