import { useEffect, useMemo, useRef, useState } from 'react'
import { cn } from '@app/lib/utils'
import { useReducedMotion } from '@app/ui/useReducedMotion'
import { markGap, messageMarks, type MessageMark } from './messageMarks'
import type { TranscriptEntry } from './runView'
import { useCurrentMessage } from './useCurrentMessage'

interface JumpRailProps {
  entries: TranscriptEntry[]
  /** Where the transcript's window starts: marks before it have no element yet. */
  start: number
  scroller: React.RefObject<HTMLElement | null>
  /** Widens the window to this entry; true when it did (the entry mounts on the next render). */
  reveal(at: number): boolean
  onJump?(): void
}

/** Where a message lands: just under the 44 px top fade of the conversation, plus 12. */
const landing = 56
const tolerance = 2

// Outside the component: the element is the caller's, the rail only scrolls it.
function scrollBy(el: HTMLElement, distance: number): void {
  el.scrollTop += distance
}

/** A rail of dashes in the conversation's left gutter, one per message of the user's; a click jumps to it. */
export function JumpRail({
  entries,
  start,
  scroller,
  reveal,
  onJump
}: JumpRailProps): React.JSX.Element | null {
  const marks = useMemo(() => messageMarks(entries), [entries])
  const rendered = marks.filter((mark) => mark.index >= start)
  const seen = useCurrentMessage(
    scroller,
    rendered.map((mark) => mark.key)
  )
  const before = marks.length - rendered.length
  const current = seen ?? (before > 0 ? marks[before - 1] : marks[0])?.key ?? null

  const height = useScrollerHeight(scroller, marks.length > 40)
  const gap = markGap(marks.length, height)
  const reduced = useReducedMotion()

  // Ends the pending correction of the last jump: its frame, its scrollend and the reader-takes-over listeners.
  const pending = useRef<(() => void) | null>(null)
  useEffect(() => () => pending.current?.(), [])

  function scrollToMessage(key: string, end: () => void, undo: Array<() => void>): void {
    const el = scroller.current
    const message = el
      ? Array.from(el.querySelectorAll<HTMLElement>('[data-message]')).find((m) => m.dataset.message === key)
      : undefined
    if (!el || !message) return end()
    const offset = (): number =>
      message.getBoundingClientRect().top - el.getBoundingClientRect().top - landing
    const target = el.scrollTop + offset()
    message.focus({ preventScroll: true })
    if (Math.abs(target - el.scrollTop) <= tolerance) return end()
    // Turns shown for the first time during the scroll replace content-visibility's height estimate.
    const correct = (): void => {
      const off = offset()
      if (Math.abs(off) > tolerance) scrollBy(el, off)
      end()
    }
    if (reduced || typeof el.scrollTo !== 'function') {
      scrollBy(el, target - el.scrollTop)
      const frame = requestAnimationFrame(correct)
      undo.push(() => cancelAnimationFrame(frame))
    } else {
      el.scrollTo({ top: target, behavior: 'smooth' })
      el.addEventListener('scrollend', correct, { once: true })
      undo.push(() => el.removeEventListener('scrollend', correct))
    }
  }

  function jump(mark: MessageMark): void {
    pending.current?.()
    onJump?.()
    const el = scroller.current
    const undo: Array<() => void> = []
    const end = (): void => {
      undo.forEach((fn) => fn())
      if (pending.current === end) pending.current = null
    }
    pending.current = end
    if (el) {
      for (const type of ['wheel', 'pointerdown', 'keydown']) {
        el.addEventListener(type, end, { passive: true })
        undo.push(() => el.removeEventListener(type, end))
      }
    }
    if (reveal(mark.index)) {
      const frame = requestAnimationFrame(() => scrollToMessage(mark.key, end, undo))
      undo.push(() => cancelAnimationFrame(frame))
    } else {
      scrollToMessage(mark.key, end, undo)
    }
  }

  if (marks.length === 0) return null
  return (
    <nav
      aria-label="Messages"
      className="pointer-events-auto absolute top-0 right-full mr-3 hidden w-4 -translate-y-1/2 flex-col @min-[760px]:flex"
    >
      {marks.map((mark, index) => (
        <button
          key={mark.key}
          type="button"
          aria-label={mark.label === '' ? `Message ${index + 1}` : `Message ${index + 1}: ${mark.label}`}
          aria-current={mark.key === current ? 'true' : undefined}
          className="flex w-4 items-center rounded-sm outline-none focus-visible:ring-2 focus-visible:ring-ring/50"
          style={{ height: gap + 2 }}
          onClick={() => jump(mark)}
        >
          <span
            aria-hidden
            className={cn(
              'h-0.5 rounded-full transition-[width] duration-160',
              mark.key === current ? 'w-3.5 bg-foreground' : 'w-2 bg-border-strong'
            )}
          />
        </button>
      ))}
    </nav>
  )
}

/** The scroller's visible height, watched only when `watch` (the gap between dashes depends on it above 40 marks). */
function useScrollerHeight(scroller: React.RefObject<HTMLElement | null>, watch: boolean): number {
  const [height, setHeight] = useState(0)
  useEffect(() => {
    const el = scroller.current
    if (!watch || !el || typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(() => setHeight(el.clientHeight))
    observer.observe(el)
    return () => observer.disconnect()
  }, [scroller, watch])
  return watch ? height : 0
}
