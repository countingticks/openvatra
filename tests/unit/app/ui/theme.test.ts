import { afterEach, describe, expect, it, vi } from 'vitest'
import { followColorScheme } from '@app/ui/theme'

/** A controllable prefers-color-scheme: tests flip it like Windows (or Settings → Theme) would. */
function fakeColorScheme(dark: boolean): { set(dark: boolean): void } {
  const listeners = new Set<() => void>()
  const media = {
    matches: dark,
    addEventListener: (_: string, listener: () => void) => listeners.add(listener),
    removeEventListener: (_: string, listener: () => void) => listeners.delete(listener)
  }
  vi.stubGlobal('matchMedia', (query: string) => {
    expect(query).toBe('(prefers-color-scheme: dark)')
    return media
  })
  return {
    set(value) {
      media.matches = value
      listeners.forEach((listener) => listener())
    }
  }
}

/** Replaces requestAnimationFrame with a queue the test steps through. */
function frameQueue(): { flushFrame(): void; queued(): number } {
  let next = 1
  let queue = new Map<number, () => void>()
  vi.stubGlobal('requestAnimationFrame', (callback: () => void) => {
    queue.set(next, callback)
    return next++
  })
  vi.stubGlobal('cancelAnimationFrame', (id: number) => queue.delete(id))
  return {
    flushFrame() {
      const due = [...queue.values()]
      queue = new Map()
      due.forEach((callback) => callback())
    },
    queued: () => queue.size
  }
}

afterEach(() => {
  vi.unstubAllGlobals()
  document.documentElement.classList.remove('dark')
  document.documentElement.removeAttribute('data-theme-switching')
})

describe('followColorScheme', () => {
  it('applies dark at once when the scheme is dark', () => {
    fakeColorScheme(true)

    followColorScheme()

    expect(document.documentElement).toHaveClass('dark')
  })

  it('stays light when the scheme is light', () => {
    fakeColorScheme(false)

    followColorScheme()

    expect(document.documentElement).not.toHaveClass('dark')
  })

  it('follows changes live, both ways', () => {
    const scheme = fakeColorScheme(false)
    followColorScheme()

    scheme.set(true)
    expect(document.documentElement).toHaveClass('dark')

    scheme.set(false)
    expect(document.documentElement).not.toHaveClass('dark')
  })

  it('stops following once told to', () => {
    const scheme = fakeColorScheme(false)
    const stop = followColorScheme()

    stop()
    scheme.set(true)

    expect(document.documentElement).not.toHaveClass('dark')
  })

  it('sets no switching attribute and queues no frame at start-up', () => {
    fakeColorScheme(true)
    const frames = frameQueue()

    followColorScheme()

    expect(document.documentElement).not.toHaveAttribute('data-theme-switching')
    expect(frames.queued()).toBe(0)
  })

  it('marks a live switch together with dark, for two frames', () => {
    const scheme = fakeColorScheme(false)
    const frames = frameQueue()
    followColorScheme()

    scheme.set(true)
    expect(document.documentElement).toHaveClass('dark')
    expect(document.documentElement).toHaveAttribute('data-theme-switching')

    frames.flushFrame()
    expect(document.documentElement).toHaveAttribute('data-theme-switching')

    frames.flushFrame()
    expect(document.documentElement).not.toHaveAttribute('data-theme-switching')
  })

  it('keeps the mark until two frames after the latest of two quick switches', () => {
    const scheme = fakeColorScheme(false)
    const frames = frameQueue()
    followColorScheme()

    scheme.set(true)
    frames.flushFrame()
    scheme.set(false)
    frames.flushFrame()
    expect(document.documentElement).toHaveAttribute('data-theme-switching')

    frames.flushFrame()
    expect(document.documentElement).not.toHaveAttribute('data-theme-switching')
  })

  it('removes the mark when stopped, and nothing runs afterwards', () => {
    const scheme = fakeColorScheme(false)
    const frames = frameQueue()
    const stop = followColorScheme()
    scheme.set(true)

    stop()

    expect(document.documentElement).not.toHaveAttribute('data-theme-switching')
    expect(frames.queued()).toBe(0)
  })
})
