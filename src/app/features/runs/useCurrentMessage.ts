import { useEffect, useState } from 'react'

/** The share of the view, from its top, that counts as "being read". */
const band = 0.4

/**
 * The message being read: the last of `keys` (the rendered messages of the user's, top to bottom, each on an element
 * `data-message="<key>"` inside `scroller`) whose top is at or above the end of the view's top 40%. Measured on
 * mount and on each scroll (once per frame) rather than tracked through intersection changes, which miss a message
 * that jumps across the band in one step. `null` before any has.
 */
export function useCurrentMessage(
  scroller: React.RefObject<HTMLElement | null>,
  keys: readonly string[]
): string | null {
  const id = keys.join('\n')
  // Tagged with the key set it was computed for, so a stale answer is never shown for a new set.
  const [current, setCurrent] = useState<{ id: string; key: string | null }>({ id, key: null })

  useEffect(() => {
    const root = scroller.current
    if (!root || id === '') return
    const wanted = new Set(id.split('\n'))
    const measure = (): void => {
      const limit = root.getBoundingClientRect().top + band * root.clientHeight
      let key: string | null = null
      for (const element of root.querySelectorAll<HTMLElement>('[data-message]')) {
        const name = element.dataset.message ?? ''
        if (wanted.has(name) && element.getBoundingClientRect().top <= limit) key = name
      }
      setCurrent({ id, key })
    }
    let frame = 0
    const onScroll = (): void => {
      if (frame === 0) {
        frame = requestAnimationFrame(() => {
          frame = 0
          measure()
        })
      }
    }
    onScroll()
    root.addEventListener('scroll', onScroll, { passive: true })
    return () => {
      root.removeEventListener('scroll', onScroll)
      cancelAnimationFrame(frame)
    }
  }, [scroller, id])

  return current.id === id ? current.key : null
}
