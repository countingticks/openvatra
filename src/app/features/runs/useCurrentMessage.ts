import { useEffect, useState } from 'react'

/**
 * The message being read: the last of `keys` (the rendered messages of the user's, top to bottom, each on an element
 * `data-message="<key>"` inside `scroller`) that is in, or has scrolled up out of, the top 40% of the view.
 * `null` before any has, and where IntersectionObserver is missing.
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
    if (!root || typeof IntersectionObserver === 'undefined' || id === '') return
    const ordered = id.split('\n')
    const wanted = new Set(ordered)
    const passed = new Set<string>()
    const observer = new IntersectionObserver(
      (seen) => {
        for (const entry of seen) {
          const key = (entry.target as HTMLElement).dataset.message
          if (key === undefined) continue
          const above = entry.boundingClientRect.top < (entry.rootBounds?.top ?? 0)
          if (entry.isIntersecting || above) passed.add(key)
          else passed.delete(key)
        }
        setCurrent({ id, key: ordered.findLast((key) => passed.has(key)) ?? null })
      },
      { root, rootMargin: '0px 0px -60% 0px', threshold: 0 }
    )
    root.querySelectorAll<HTMLElement>('[data-message]').forEach((element) => {
      if (wanted.has(element.dataset.message ?? '')) observer.observe(element)
    })
    return () => observer.disconnect()
  }, [scroller, id])

  return current.id === id ? current.key : null
}
