import { act, fireEvent, screen, within } from '@testing-library/react'
import { useRef, useState } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { RunSnapshot, Transcript as Wire, TranscriptItem } from '@app/core/generated'
import { runView, Transcript } from '@app/features/runs'
import { renderWithStore } from '../../../renderWithStore'

const run = (id: string, seq: number): RunSnapshot => ({
  id,
  chatId: 'c1',
  state: 'done',
  profile: 'chat',
  model: 'tiny',
  seq,
  error: null
})

function transcript(items: TranscriptItem[], runs: RunSnapshot[] = [run('r1', 1)]): Wire {
  return {
    seq: 10,
    items,
    runs,
    activeRun: null,
    context: { used: 0, size: 0, parts: { system: 0, messages: 0, messageCount: 0, search: 0, files: 0 } }
  }
}

const input = (seq: number, text: string, runId = 'r1'): TranscriptItem => ({
  kind: 'input',
  seq,
  runId,
  time: 0,
  text
})

const answer = (seq: number, overrides: Partial<TranscriptItem> = {}, runId = 'r1'): TranscriptItem => ({
  kind: 'answer',
  seq,
  runId,
  time: 0,
  parts: [{ kind: 'text', text: 'An answer' }],
  stats: {
    promptTokens: 1,
    answerTokens: 1,
    exact: true,
    tokensPerSecond: 1,
    firstTokenMs: 1,
    durationMs: 1,
    contextSize: 8192,
    reasoningMs: 0
  },
  partial: false,
  ...overrides
})

/** Three turns in one run. */
const three = transcript([
  input(1, 'First'),
  answer(2),
  input(3, 'Second'),
  answer(4),
  input(5, 'Third'),
  answer(6)
])

interface Props {
  wires: Wire[]
  withScroller?: boolean
  onJump?: () => void
}

/** The transcript inside the element it scrolls in, the way ChatScreen renders it. */
function Harness({ wires, withScroller = true, onJump }: Props): React.JSX.Element {
  const scroller = useRef<HTMLDivElement>(null)
  const [at, setAt] = useState(0)
  return (
    <>
      <button type="button" onClick={() => setAt(1)}>
        Rewind
      </button>
      <div ref={scroller} role="log" aria-label="Conversation">
        <div>
          <Transcript
            view={runView(wires[at])}
            model="tiny"
            modelLoading={false}
            onContinue={vi.fn()}
            onOpenModelSettings={vi.fn()}
            onRegenerate={vi.fn()}
            onEdit={vi.fn().mockResolvedValue(undefined)}
            onRewind={vi.fn().mockResolvedValue(undefined)}
            scroller={withScroller ? scroller : undefined}
            onJump={onJump}
          />
        </div>
      </div>
    </>
  )
}

/** A fake IntersectionObserver that records its observers, so a test can report what is in view. */
interface FakeObserver {
  options: IntersectionObserverInit | undefined
  observed: Element[]
  callback: IntersectionObserverCallback
}
let observers: FakeObserver[] = []

function stubObserver(): void {
  observers = []
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      private readonly fake: FakeObserver
      constructor(callback: IntersectionObserverCallback, options?: IntersectionObserverInit) {
        this.fake = { options, observed: [], callback }
        observers.push(this.fake)
      }
      observe(element: Element): void {
        this.fake.observed.push(element)
      }
      disconnect = vi.fn()
      unobserve = vi.fn()
    }
  )
}

/** Reports the message in the top band to the rail's observer (the one with the top 40% root margin). */
function inBand(...keys: string[]): void {
  const fake = observers.filter((o) => o.options?.rootMargin === '0px 0px -60% 0px').at(-1)!
  const entries = fake.observed
    .filter((el) => keys.includes((el as HTMLElement).dataset.message ?? ''))
    .map((target) => ({
      target,
      isIntersecting: true,
      boundingClientRect: { top: 10 },
      rootBounds: { top: 0 }
    }))
  act(() => fake.callback(entries as unknown as IntersectionObserverEntry[], {} as IntersectionObserver))
}

const log = (): HTMLElement => screen.getByRole('log', { name: 'Conversation' })
const marks = (): HTMLElement[] =>
  screen.queryAllByRole('button', { name: /^Message \d/ }).filter((b) => b.closest('nav') !== null)
const messageEl = (key: string): HTMLElement =>
  Array.from(log().querySelectorAll<HTMLElement>('[data-message]')).find((m) => m.dataset.message === key)!

let scrollTop = 0
/** Where each message's top is, by key; the log's own top is 100. */
let tops: Record<string, number> = {}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['requestAnimationFrame', 'cancelAnimationFrame'] })
  stubObserver()
  scrollTop = 500
  tops = {}
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
    const top = this.getAttribute('role') === 'log' ? 100 : (tops[this.dataset.message ?? ''] ?? 0)
    return { top } as DOMRect
  })
})

afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  document.documentElement.removeAttribute('data-motion')
})

/** Gives the log a plain scrollTop and a recorded scrollTo. */
function scrollable(): ReturnType<typeof vi.fn> {
  const scrollTo = vi.fn()
  Object.defineProperty(log(), 'scrollTop', {
    get: () => scrollTop,
    set: (value: number) => (scrollTop = value),
    configurable: true
  })
  Object.defineProperty(log(), 'scrollTo', { value: scrollTo, configurable: true })
  return scrollTo
}

describe('JumpRail', () => {
  it('lists the messages of the user, top to bottom, from three on', () => {
    renderWithStore(<Harness wires={[three, three]} />)

    expect(screen.getByRole('navigation', { name: 'Messages' })).toBeInTheDocument()
    expect(marks().map((mark) => mark.getAttribute('aria-label'))).toEqual([
      'Message 1: First',
      'Message 2: Second',
      'Message 3: Third'
    ])
  })

  it('shows no rail for two messages, and one for a third queued into the run', () => {
    const two = transcript([input(1, 'A'), answer(2), input(3, 'B'), answer(4)])
    const queued = transcript([input(1, 'A'), answer(2), input(3, 'B'), answer(4), input(5, 'C')])

    const { unmount } = renderWithStore(<Harness wires={[two, two]} />)
    expect(screen.queryByRole('navigation', { name: 'Messages' })).not.toBeInTheDocument()
    unmount()

    renderWithStore(<Harness wires={[queued, queued]} />)
    expect(marks()).toHaveLength(3)
  })

  it('drops the mark of a rewound turn', () => {
    const four = transcript([...three.items, input(7, 'Fourth'), answer(8)])
    renderWithStore(<Harness wires={[four, three]} />)
    expect(marks()).toHaveLength(4)

    fireEvent.click(screen.getByRole('button', { name: 'Rewind' }))

    expect(marks().map((mark) => mark.getAttribute('aria-label'))).toEqual([
      'Message 1: First',
      'Message 2: Second',
      'Message 3: Third'
    ])
  })

  it('shows no rail without a scroller', () => {
    renderWithStore(<Harness wires={[three, three]} withScroller={false} />)

    expect(screen.queryByRole('navigation', { name: 'Messages' })).not.toBeInTheDocument()
  })

  it('marks the message in the top band as current, and the first when none has passed', () => {
    renderWithStore(<Harness wires={[three, three]} />)
    expect(marks()[0]).toHaveAttribute('aria-current', 'true')

    inBand('seq:3')

    expect(marks().map((mark) => mark.getAttribute('aria-current'))).toEqual([null, 'true', null])
  })

  describe('jumping', () => {
    it('calls onJump, scrolls smoothly to the message just under the fade and focuses it', () => {
      const onJump = vi.fn()
      renderWithStore(<Harness wires={[three, three]} onJump={onJump} />)
      const scrollTo = scrollable()
      tops['seq:3'] = 700

      fireEvent.click(screen.getByRole('button', { name: 'Message 2: Second' }))

      expect(onJump).toHaveBeenCalledOnce()
      // 500 + (700 - 100) - 56
      expect(scrollTo).toHaveBeenCalledWith({ top: 1044, behavior: 'smooth' })
      expect(messageEl('seq:3')).toHaveFocus()
    })

    it('sets scrollTop with reduced motion, and corrects after a frame when the message moved', () => {
      document.documentElement.setAttribute('data-motion', 'reduce')
      renderWithStore(<Harness wires={[three, three]} />)
      const scrollTo = scrollable()
      tops['seq:3'] = 700

      fireEvent.click(screen.getByRole('button', { name: 'Message 2: Second' }))
      expect(scrollTop).toBe(1044)
      expect(scrollTo).not.toHaveBeenCalled()

      tops['seq:3'] = 300
      act(() => vi.advanceTimersToNextFrame())
      // 300 is 144 px below where it should land (100 + 56).
      expect(scrollTop).toBe(1188)
    })

    it('corrects on scrollend when the message moved, but not after the reader took over', () => {
      renderWithStore(<Harness wires={[three, three]} />)
      scrollable()
      tops['seq:3'] = 700
      fireEvent.click(screen.getByRole('button', { name: 'Message 2: Second' }))

      tops['seq:3'] = 300
      fireEvent(log(), new Event('scrollend'))
      expect(scrollTop).toBe(644)

      scrollTop = 500
      tops['seq:3'] = 700
      fireEvent.click(screen.getByRole('button', { name: 'Message 2: Second' }))
      fireEvent.wheel(log())
      tops['seq:3'] = 300
      fireEvent(log(), new Event('scrollend'))
      expect(scrollTop).toBe(500)
    })

    it('shows older turns first, then scrolls to the first message after a frame', () => {
      stubObserver()
      const turns = Array.from({ length: 8 }, (_, index) => index + 1)
      const long = transcript(
        turns.flatMap((n) => [
          input(n * 2 - 1, `Question ${n}`, `r${n}`),
          answer(n * 2, { parts: [{ kind: 'text', text: `Answer ${n} ` + 'word '.repeat(600) }] }, `r${n}`)
        ]),
        turns.map((n) => run(`r${n}`, n * 2))
      )
      renderWithStore(<Harness wires={[long, long]} />)
      const scrollTo = scrollable()
      tops['seq:1'] = 150
      expect(screen.queryByText('Question 1')).not.toBeInTheDocument()

      fireEvent.click(screen.getByRole('button', { name: 'Message 1: Question 1' }))

      expect(screen.getByText('Question 1')).toBeInTheDocument()
      expect(scrollTo).not.toHaveBeenCalled()
      act(() => vi.advanceTimersToNextFrame())
      // 500 + (150 - 100) - 56
      expect(scrollTo).toHaveBeenCalledWith({ top: 494, behavior: 'smooth' })
    })
  })

  describe('the list', () => {
    const nav = (): HTMLElement => screen.getByRole('navigation', { name: 'Messages' })
    const panel = (): HTMLElement | null => nav().querySelector<HTMLElement>('[aria-hidden]:not(span)')

    it('opens on hover with every label, the current one bold, and closes when the pointer leaves', () => {
      renderWithStore(<Harness wires={[three, three]} />)
      expect(panel()).toBeNull()

      fireEvent.pointerEnter(nav())

      expect(within(panel()!).getByText('First')).toHaveClass('font-semibold')
      expect(within(panel()!).getByText('Second')).not.toHaveClass('font-semibold')
      expect(within(panel()!).getByText('Third')).toBeInTheDocument()

      fireEvent.pointerLeave(nav())
      expect(panel()).toBeNull()
    })

    it('opens on focus, closes on Escape, and closes when focus moves away', () => {
      renderWithStore(<Harness wires={[three, three]} />)

      act(() => marks()[1].focus())
      expect(panel()).not.toBeNull()
      // The pointer leaving does not close it while a mark has focus.
      fireEvent.pointerLeave(nav())
      expect(panel()).not.toBeNull()

      fireEvent.keyDown(marks()[1], { key: 'Escape' })
      expect(panel()).toBeNull()

      act(() => marks()[1].blur())
      act(() => marks()[2].focus())
      expect(panel()).not.toBeNull()
      act(() => marks()[2].blur())
      expect(panel()).toBeNull()
    })

    it('jumps to a clicked line and closes', () => {
      renderWithStore(<Harness wires={[three, three]} />)
      const scrollTo = scrollable()
      tops['seq:5'] = 700
      fireEvent.pointerEnter(nav())

      fireEvent.click(within(panel()!).getByText('Third'))

      expect(scrollTo).toHaveBeenCalledWith({ top: 1044, behavior: 'smooth' })
      expect(panel()).toBeNull()
    })
  })
})
