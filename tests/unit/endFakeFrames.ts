import { cleanup } from '@testing-library/react'
import { vi } from 'vitest'

/**
 * For the `afterEach` of tests that fake `requestAnimationFrame`, instead of `vi.useRealTimers()`. The store tells its
 * subscribers on the next frame and keeps a real timer as a fallback. A faked frame that never runs leaves that timer
 * pending, and it throws when it fires after the file's jsdom is gone. So unmount, then run the frames still waiting.
 */
export function endFakeFrames(): void {
  cleanup()
  vi.runOnlyPendingTimers()
  vi.useRealTimers()
}
