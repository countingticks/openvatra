import { act, fireEvent, render, screen } from '@testing-library/react'
import { useRef, useState } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { FindBar } from '@app/features/runs'
import type { TranscriptEntry } from '@app/features/runs/runView'

const entry = (key: string, text: string): TranscriptEntry => ({
  kind: 'answer',
  key,
  runId: 'r1',
  seq: 1,
  time: 0,
  parts: [{ kind: 'text', text }],
  search: null,
  stats: null,
  partial: false,
  failed: false
})

const three = [entry('e1', 'zebra one'), entry('e2', 'zebra two'), entry('e3', 'zebra three')]

let onReveal = vi.fn<(key: string) => void>()
let onClose = vi.fn<() => void>()
let scrollIntoView = vi.fn()
let highlights = new Map<string, Set<Range>>()

/** The transcript's part: a scroller holding the rendered entries, which `onReveal` adds to. */
function Harness({
  entries,
  shown,
  rendered
}: {
  entries: TranscriptEntry[]
  shown?: string[]
  rendered?: (entry: TranscriptEntry) => string
}): React.JSX.Element {
  const scroller = useRef<HTMLDivElement>(null)
  const [visible, setVisible] = useState(shown ?? entries.map((item) => item.key))
  const textOf =
    rendered ??
    ((item: TranscriptEntry) => (item.kind === 'answer' ? item.parts.map((part) => part.text).join('') : ''))
  return (
    <>
      <FindBar
        entries={entries}
        scroller={scroller}
        onReveal={(key) => {
          onReveal(key)
          setVisible((keys) => [...keys, key])
        }}
        onClose={onClose}
      />
      <div ref={scroller}>
        {entries
          .filter((item) => visible.includes(item.key))
          .map((item) => (
            <div key={item.key} data-entry={item.key}>
              <div data-find>{textOf(item)}</div>
            </div>
          ))}
      </div>
    </>
  )
}

const field = (): HTMLElement => screen.getByRole('textbox', { name: 'Find in chat' })
const status = (): string => screen.getByRole('status').textContent ?? ''

const type = (value: string): void => {
  fireEvent.change(field(), { target: { value } })
  act(() => vi.advanceTimersByTime(150))
}

beforeEach(() => {
  vi.useFakeTimers()
  onReveal = vi.fn()
  onClose = vi.fn()
  scrollIntoView = vi.fn()
  Element.prototype.scrollIntoView = scrollIntoView
  highlights = new Map()
  vi.stubGlobal('CSS', { highlights })
  vi.stubGlobal(
    'Highlight',
    class extends Set<Range> {
      constructor(...ranges: Range[]) {
        super(ranges)
      }
    }
  )
})

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  // @ts-expect-error jsdom has no scrollIntoView; the stub is removed again.
  delete Element.prototype.scrollIntoView
})

describe('FindBar', () => {
  it('counts the matches 150 ms after the last keystroke, the newest being current', () => {
    render(<Harness entries={three} />)

    fireEvent.change(field(), { target: { value: 'zebra' } })
    act(() => vi.advanceTimersByTime(149))
    expect(status()).toBe('')
    act(() => vi.advanceTimersByTime(1))

    expect(status()).toBe('3 of 3')
  })

  it('says "No matches" and disables the buttons, and shows no count below 2 characters', () => {
    render(<Harness entries={three} />)

    type('zz')
    expect(status()).toBe('No matches')
    expect(screen.getByRole('button', { name: 'Previous match' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Next match' })).toBeDisabled()

    type('z')
    expect(status()).toBe('')
  })

  it('wraps from the last match to the first and back with Enter and Shift+Enter', () => {
    render(<Harness entries={three} />)
    type('zebra')

    fireEvent.keyDown(field(), { key: 'Enter' })
    expect(status()).toBe('1 of 3')

    fireEvent.keyDown(field(), { key: 'Enter', shiftKey: true })
    expect(status()).toBe('3 of 3')
  })

  it('reveals the entry of a match that is not rendered and scrolls once it is', () => {
    render(<Harness entries={three} shown={['e1', 'e2']} />)

    type('zebra')

    expect(onReveal).toHaveBeenCalledWith('e3')
    expect(scrollIntoView).toHaveBeenCalledTimes(1)
    expect(scrollIntoView.mock.contexts[0]).toHaveTextContent('zebra three')
  })

  it('scrolls the entry itself to the centre when the match has no rendered text', () => {
    render(<Harness entries={three} rendered={() => 'formula'} />)

    type('zebra')

    expect(scrollIntoView).toHaveBeenCalledTimes(1)
    expect(scrollIntoView).toHaveBeenCalledWith({ block: 'center' })
    expect((scrollIntoView.mock.contexts[0] as HTMLElement).getAttribute('data-entry')).toBe('e3')
  })

  it('keeps the current match through a recount without scrolling', () => {
    const view = render(<Harness entries={three} />)
    type('zebra')
    fireEvent.keyDown(field(), { key: 'Enter', shiftKey: true })
    expect(status()).toBe('2 of 3')
    const scrolls = scrollIntoView.mock.calls.length

    view.rerender(<Harness entries={three.slice(0, 2)} />)

    expect(status()).toBe('2 of 2')
    expect(scrollIntoView).toHaveBeenCalledTimes(scrolls)
  })

  it('highlights every rendered match and the current one, and clears them on Esc and unmount', () => {
    const view = render(<Harness entries={three} />)

    type('zebra')
    expect(highlights.get('find')?.size).toBe(3)
    expect(highlights.get('find-current')?.size).toBe(1)

    fireEvent.keyDown(field(), { key: 'Escape' })
    expect(onClose).toHaveBeenCalledTimes(1)

    view.unmount()
    expect(highlights.has('find')).toBe(false)
    expect(highlights.has('find-current')).toBe(false)
  })
})
