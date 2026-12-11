import { resolve } from 'path'
import { defineConfig } from 'vitest/config'
import react from '@vitejs/plugin-react'

// Unit and component tests. They run in Node with jsdom (a simulated browser), not in Electron.
export default defineConfig({
  plugins: [react()],
  resolve: {
    alias: {
      '@app': resolve('src/app'),
      '@shared': resolve('src/shared')
    }
  },
  test: {
    environment: 'jsdom',
    include: ['tests/unit/**/*.test.{ts,tsx}'],
    setupFiles: ['tests/setup.ts'],
    // Worker threads start faster than the default child processes, which matters with over a hundred jsdom files.
    pool: 'threads'
  }
})
