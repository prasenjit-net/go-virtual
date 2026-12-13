import React from 'react'
import ReactDOM from 'react-dom/client'
import { MutationCache, QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { BrowserRouter } from 'react-router-dom'
import App from './App'
import './index.css'
import { useWriteErrors } from './services/writeErrors'

const queryClient = new QueryClient({
    // A 409 or a read-only 403 from any save shows the write-error banner.
    mutationCache: new MutationCache({
        onError: (err) => useWriteErrors.getState().report(err),
    }),
    defaultOptions: {
        queries: {
            staleTime: 5000,
            refetchOnWindowFocus: false,
        },
    },
})

ReactDOM.createRoot(document.getElementById('root')!).render(
    <React.StrictMode>
        <QueryClientProvider client={queryClient}>
            <BrowserRouter basename="/_ui">
                <App />
            </BrowserRouter>
        </QueryClientProvider>
    </React.StrictMode>,
)
