import { useEffect, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { ChevronDown, ChevronUp, X } from 'lucide-react'
import { Button } from '@app/ui/button'
import { Hint } from '@app/ui/Hint'
import { findMatches, findMinLength, openCollapsed, textRanges, type FindMatch } from './findText'
import type { TranscriptEntry } from './runView'

export interface FindBarHandle {
  /** Focuses and selects the input. */
  focus(): void
}

interface FindBarProps {
  ref?: React.Ref<FindBarHandle>
  entries: TranscriptEntry[]
  /** The element the transcript scrolls in; its rendered entries are what gets highlighted. */
  scroller: React.RefObject<HTMLElement | null>
  /** Asks the transcript to render this entry (it may be older than its window). */
  onReveal(key: string): void
  onClose(): void
}

/** How long after the last keystroke the matches are counted. */
const debounceMs = 150

const supportsHighlights = (): boolean => typeof CSS !== 'undefined' && 'highlights' in CSS

const entryElement = (scroller: HTMLElement, key: string): Element | undefined =>
  Array.from(scroller.querySelectorAll('[data-entry]')).find((el) => el.getAttribute('data-entry') === key)

const sameMatch = (a: FindMatch, b: FindMatch): boolean => a.key === b.key && a.index === b.index

/** Find in the open chat: counts matches over every entry, moves between them and highlights what is rendered. */
export function FindBar({ ref, entries, scroller, onReveal, onClose }: FindBarProps): React.JSX.Element {
  const input = useRef<HTMLInputElement>(null)
  const [text, setText] = useState('')
  // The trimmed text the matches are counted for: `text` after the debounce.
  const [query, setQuery] = useState('')
  const [current, setCurrent] = useState<FindMatch | null>(null)
  // The match to scroll to once its entry is rendered.
  const pending = useRef<FindMatch | null>(null)
  const latest = useRef({ entries, query })
  useLayoutEffect(() => {
    latest.current = { entries, query }
  })

  const matches = useMemo(() => findMatches(entries, query), [entries, query])
  // A match that is gone (a rewound turn, a new query) leaves the newest one current.
  const found = current ? matches.findIndex((match) => sameMatch(match, current)) : -1
  const index = matches.length === 0 ? -1 : found >= 0 ? found : matches.length - 1
  const active = index >= 0 ? matches[index] : null

  useImperativeHandle(ref, () => ({
    focus: () => {
      input.current?.focus()
      input.current?.select()
    }
  }))

  useEffect(() => {
    input.current?.focus()
  }, [])

  // Esc closes from the input and from the buttons; the handler sits on the bar, which is not itself interactive.
  const bar = useRef<HTMLDivElement>(null)
  const close = useRef(onClose)
  useLayoutEffect(() => {
    close.current = onClose
  })
  useEffect(() => {
    const el = bar.current
    if (!el) return
    const onKey = (event: KeyboardEvent): void => {
      if (event.key !== 'Escape') return
      event.preventDefault()
      close.current()
    }
    el.addEventListener('keydown', onKey)
    return () => el.removeEventListener('keydown', onKey)
  }, [])

  const go = (match: FindMatch): void => {
    setCurrent(match)
    pending.current = match
    onReveal(match.key)
  }

  const commit = (value: string): void => {
    const trimmed = value.trim()
    if (trimmed === latest.current.query) return
    setQuery(trimmed)
    const list = findMatches(latest.current.entries, trimmed)
    const newest = list.at(-1)
    if (newest) go(newest)
    else {
      pending.current = null
      setCurrent(null)
    }
  }

  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const typed = (value: string): void => {
    setText(value)
    clearTimeout(timer.current)
    timer.current = setTimeout(() => commit(value), debounceMs)
  }
  useEffect(() => () => clearTimeout(timer.current), [])

  const move = (step: 1 | -1): void => {
    if (text.trim() !== query) {
      // Enter before the debounce fired: the typed text is what to find.
      clearTimeout(timer.current)
      commit(text)
      return
    }
    if (matches.length === 0) return
    go(matches[(index + step + matches.length) % matches.length])
  }

  const highlight = (): void => {
    const el = scroller.current
    if (!el || !supportsHighlights()) return
    if (query.length < findMinLength) {
      CSS.highlights.delete('find')
      CSS.highlights.delete('find-current')
      return
    }
    const all = Array.from(el.querySelectorAll('[data-find]')).flatMap((node) => textRanges(node, query))
    CSS.highlights.set('find', new Highlight(...all))
    const holder = active && entryElement(el, active.key)?.querySelector('[data-find]')
    const range = active && holder ? textRanges(holder, query)[active.index] : undefined
    CSS.highlights.set('find-current', range ? new Highlight(range) : new Highlight())
  }

  // After every commit while a move waits for its entry: scrolls once it is rendered (a reveal takes a commit).
  useLayoutEffect(() => {
    const target = pending.current
    const el = scroller.current
    if (!target || !el) return
    if (!latest.current.entries.some((entry) => entry.key === target.key)) {
      pending.current = null
      return
    }
    const holder = entryElement(el, target.key)?.querySelector('[data-find]')
    if (!holder) return
    pending.current = null
    const range = textRanges(holder, latest.current.query)[target.index]
    const start = range && (range.startContainer.parentElement ?? holder)
    if (range && start) {
      // An opened block re-renders after this commit; the scroll waits for its new height.
      const opening = start.closest('[data-state="collapsed"]') !== null
      openCollapsed(range.startContainer, holder)
      if (opening) queueMicrotask(() => start.scrollIntoView({ block: 'center' }))
      else start.scrollIntoView({ block: 'center' })
    } else {
      entryElement(el, target.key)?.scrollIntoView({ block: 'center' })
    }
    highlight()
  })

  useLayoutEffect(highlight, [query, matches, index]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(
    () => () => {
      if (!supportsHighlights()) return
      CSS.highlights.delete('find')
      CSS.highlights.delete('find-current')
    },
    []
  )

  const count =
    matches.length > 0
      ? `${index + 1} of ${matches.length}`
      : query.length >= findMinLength
        ? 'No matches'
        : ''

  return (
    <div
      ref={bar}
      role="search"
      aria-label="Find in chat"
      className="flex items-center gap-1 rounded-lg border bg-popover p-1 text-popover-foreground shadow-md"
    >
      <input
        ref={input}
        type="text"
        aria-label="Find in chat"
        value={text}
        spellCheck={false}
        autoComplete="off"
        className="h-7 w-44 rounded-md bg-transparent px-2 text-sm outline-none placeholder:text-muted-foreground focus-visible:ring-2 focus-visible:ring-ring/50"
        onChange={(event) => typed(event.target.value)}
        onKeyDown={(event) => {
          if (event.key !== 'Enter') return
          event.preventDefault()
          move(event.shiftKey ? -1 : 1)
        }}
      />
      <span role="status" className="min-w-16 text-center text-xs whitespace-nowrap text-muted-foreground">
        {count}
      </span>
      <Hint label="Previous match">
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label="Previous match"
          disabled={matches.length === 0}
          onClick={() => move(-1)}
        >
          <ChevronUp aria-hidden className="size-4" />
        </Button>
      </Hint>
      <Hint label="Next match">
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label="Next match"
          disabled={matches.length === 0}
          onClick={() => move(1)}
        >
          <ChevronDown aria-hidden className="size-4" />
        </Button>
      </Hint>
      <Hint label="Close find">
        <Button variant="ghost" size="icon-sm" aria-label="Close find" onClick={onClose}>
          <X aria-hidden className="size-4" />
        </Button>
      </Hint>
    </div>
  )
}
