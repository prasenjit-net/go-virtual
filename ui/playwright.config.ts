/**
 * End-to-end smoke tests: a real go-virtual server (memory storage, serving
 * the built UI from ui/dist) driven by Chromium. Build the UI first:
 *
 *   npm run build && npm run e2e
 *
 * Locally, PW_CHANNEL=chrome uses the installed Chrome instead of a
 * downloaded browser. A server already listening on the port is reused,
 * except in CI.
 */
import { defineConfig, devices } from '@playwright/test'

const PORT = Number(process.env.E2E_PORT ?? 18190)

export default defineConfig({
    testDir: './e2e',
    testMatch: '**/*.e2e.ts',
    timeout: 60_000,
    expect: { timeout: 10_000 },
    retries: process.env.CI ? 1 : 0,
    workers: 1,
    reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : 'list',
    use: {
        baseURL: `http://localhost:${PORT}`,
        // The PWA's service worker would serve an older build between runs.
        serviceWorkers: 'block',
        trace: 'retain-on-failure',
    },
    projects: [
        {
            name: 'chromium',
            use: {
                ...devices['Desktop Chrome'],
                viewport: { width: 1440, height: 1000 },
                ...(process.env.PW_CHANNEL ? { channel: process.env.PW_CHANNEL } : {}),
            },
        },
    ],
    webServer: {
        command: `go run ./cmd/server serve --dev --port ${PORT}`,
        cwd: '..',
        env: { GOVIRTUAL_STORAGE_TYPE: 'memory', GOVIRTUAL_LOGGING_LEVEL: 'warn' },
        url: `http://localhost:${PORT}/_api/health`,
        reuseExistingServer: !process.env.CI,
        timeout: 180_000,
        stdout: 'ignore',
        stderr: 'pipe',
    },
})
