import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { Blob as NodeBlob } from 'node:buffer'
import { afterEach, beforeEach, describe, expect, it, vi, type Mock } from 'vitest'
import { coreEvent, isDeltaEvent, liveDeltas } from '@app/core/events'
import type {
  Attachment,
  Event,
  MessageStats,
  Quote,
  RunSnapshot,
  Transcript as Wire,
  TranscriptItem
} from '@app/core/generated'
import { runView, Transcript } from '@app/features/runs'
import { fullTime } from '@app/ui/relativeTime'
import { endFakeFrames } from '../../../endFakeFrames'
import { renderWithStore } from '../../../renderWithStore'
import { hintShown, showHint } from '../../../showHint'

const stats = (overrides: Partial<MessageStats> = {}): MessageStats => ({
  promptTokens: 412,
  answerTokens: 286,
  exact: true,
  tokensPerSecond: 38.2,
  firstTokenMs: 100,
  durationMs: 7500,
  contextSize: 8192,
  reasoningMs: 0,
  ...overrides
})

const run = (overrides: Partial<RunSnapshot> = {}): RunSnapshot => ({
  id: 'r1',
  chatId: 'c1',
  state: 'done',
  profile: 'chat',
  model: 'tiny',
  seq: 1,
  error: null,
  ...overrides
})

function transcript(items: TranscriptItem[], runs: RunSnapshot[] = [run()], active?: RunSnapshot): Wire {
  return {
    seq: 10,
    items,
    runs,
    activeRun: active ?? null,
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
  stats: stats(),
  partial: false,
  ...overrides
})

const summary = (seq: number, overrides: Partial<TranscriptItem> = {}): TranscriptItem => ({
  kind: 'summary',
  seq,
  runId: 'r1',
  time: 0,
  text: 'SUMMARY',
  ...overrides
})

const request = (
  seq: number,
  compactState: 'pending' | 'done' | 'failed' | 'skipped',
  runId = 'r1',
  overrides: Partial<TranscriptItem> = {}
): TranscriptItem => ({ kind: 'compact', seq, runId, time: 0, compactState, ...overrides })

const frame = (type: string, data: object, stream = 'run:r1'): Event =>
  ({ type, stream, v: 1, time: 0, data }) as Event

interface Shown extends ReturnType<typeof renderWithStore> {
  onContinue: Mock<(runId: string) => void>
  onOpenModelSettings: Mock<() => void>
  onRegenerate: Mock<() => void>
  onEdit: Mock<(runId: string, text: string, quotes: Quote[], attachments: string[]) => Promise<void>>
  onRewind: Mock<(runId: string) => Promise<void>>
  onBranch: Mock<(seq: number) => void>
  /** Dispatches a core event and lets the next animation frame render it. */
  push(event: Event): void
}

function show(
  wire: Wire,
  options: {
    modelLoading?: boolean
    onEdit?: Mock<(runId: string, text: string, quotes: Quote[], attachments: string[]) => Promise<void>>
    onRewind?: Mock<(runId: string) => Promise<void>>
    scroller?: React.RefObject<HTMLElement | null>
    header?: React.ReactNode
    reveal?: string | null
  } = {}
): Shown {
  const onContinue = vi.fn<(runId: string) => void>()
  const onOpenModelSettings = vi.fn<() => void>()
  const onRegenerate = vi.fn<() => void>()
  const onEdit =
    options.onEdit ??
    vi
      .fn<(runId: string, text: string, quotes: Quote[], attachments: string[]) => Promise<void>>()
      .mockResolvedValue(undefined)
  const onBranch = vi.fn<(seq: number) => void>()
  const onRewind = options.onRewind ?? vi.fn<(runId: string) => Promise<void>>().mockResolvedValue(undefined)
  const rendered = renderWithStore(
    <Transcript
      view={runView(wire)}
      model="tiny"
      modelLoading={options.modelLoading ?? false}
      onContinue={onContinue}
      onOpenModelSettings={onOpenModelSettings}
      onRegenerate={onRegenerate}
      onEdit={onEdit}
      onRewind={onRewind}
      onBranch={onBranch}
      header={options.header}
      scroller={options.scroller}
      reveal={options.reveal}
    />
  )
  const push = (event: Event): void => {
    act(() => {
      rendered.store.dispatch(isDeltaEvent(event) ? liveDeltas([event]) : coreEvent(event))
    })
    act(() => vi.advanceTimersToNextFrame())
  }
  return { ...rendered, onContinue, onOpenModelSettings, onRegenerate, onEdit, onRewind, onBranch, push }
}

describe('Transcript', () => {
  let writeText: ReturnType<typeof vi.fn<(text: string) => Promise<void>>>

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['requestAnimationFrame', 'cancelAnimationFrame'] })
    writeText = vi.fn<(text: string) => Promise<void>>().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
  })

  afterEach(() => {
    endFakeFrames()
  })

  it('shows the input as a bubble and the answer as markdown', () => {
    show(
      transcript([input(1, 'Make a list'), answer(2, { parts: [{ kind: 'text', text: '- one\n- two' }] })])
    )

    expect(screen.getByText('Make a list')).toBeInTheDocument()
    expect(screen.getAllByRole('listitem').map((item) => item.textContent)).toEqual(['one', 'two'])
  })

  it('marks a queued input', () => {
    show(transcript([input(1, 'A'), input(2, 'B')], [run({ state: 'running' })], run({ state: 'running' })))

    expect(screen.getByText('Queued')).toBeInTheDocument()
  })

  it('keeps the thinking collapsed until opened, labelled with its time', () => {
    show(
      transcript([
        input(1, 'Hi'),
        answer(2, {
          parts: [
            { kind: 'reasoning', text: 'Let me think' },
            { kind: 'text', text: 'Hello' }
          ],
          stats: stats({ reasoningMs: 12_000 })
        })
      ])
    )
    const disclosure = screen.getByRole('button', { name: 'Thought for 12 s' })

    expect(disclosure).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByText('Let me think')).toBeNull()
    fireEvent.click(disclosure)
    expect(disclosure).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByText('Let me think')).toBeInTheDocument()
  })

  it('labels live reasoning "Thinking…", then the time it took once text arrives', () => {
    const { push } = show(
      transcript([input(1, 'Hi')], [run({ state: 'running' })], run({ state: 'running' }))
    )

    push(frame('reasoning.delta', { text: 'hmm', n: 1 }))
    expect(screen.getByRole('button', { name: 'Thinking…' })).toBeInTheDocument()

    push(frame('message.delta', { text: 'Hello there', n: 2 }))
    expect(screen.getByRole('button', { name: /^Thought for \d+ s$/ })).toBeInTheDocument()
    expect(screen.getByText('Hello there')).toBeInTheDocument()
  })

  it('renders a live answer with its list in one piece and an open code block as plain text', () => {
    const { push } = show(
      transcript([input(1, 'Hi')], [run({ state: 'running' })], run({ state: 'running' }))
    )

    push(frame('message.delta', { text: '## Steps\n\n1. one\n\n2. two\n\n', n: 1 }))
    push(frame('message.delta', { text: '```ts\nconst a = 1\n', n: 2 }))

    expect(screen.getByRole('heading', { name: 'Steps' })).toBeInTheDocument()
    expect(screen.getAllByRole('list')).toHaveLength(1)
    expect(within(screen.getByRole('list')).getAllByRole('listitem')).toHaveLength(2)
    expect(screen.getByText('const a = 1')).toBeInTheDocument()
  })

  it('says why a live answer has not started: the lease, or the model loading', () => {
    const active = run({ state: 'queued' })
    const { push, unmount } = show(transcript([input(1, 'Hi')], [active], active))
    push(
      frame(
        'sched.state',
        { holder: 'r9', waiting: [{ runId: 'r1', time: 0, why: 'another chat is answering' }] },
        'system'
      )
    )
    expect(screen.getByText('Waiting: another chat is answering')).toBeInTheDocument()
    unmount()

    const running = run({ state: 'running' })
    show(transcript([input(1, 'Hi')], [running], running), { modelLoading: true })
    expect(screen.getByText('Loading tiny…')).toBeInTheDocument()
  })

  it('shows Reading context after a second', () => {
    vi.useFakeTimers({
      toFake: ['Date', 'setTimeout', 'clearTimeout', 'requestAnimationFrame', 'cancelAnimationFrame']
    })
    const running = run({ state: 'running' })
    const { push } = show(transcript([input(1, 'Hi')], [running], running))

    push(frame('prompt.progress', { chatId: 'c1', processed: 600, total: 1000 }))
    expect(screen.queryByText(/Reading context/)).toBeNull()

    act(() => {
      vi.advanceTimersByTime(1000)
    })
    expect(screen.getByText('Reading context… 60%')).toBeInTheDocument()

    push(frame('message.delta', { text: 'Hello', n: 1 }))
    expect(screen.queryByText(/Reading context/)).toBeNull()
    expect(screen.getByText('Hello')).toBeInTheDocument()
  })

  it('shows the model loading instead of progress', () => {
    const running = run({ state: 'running' })
    const { push } = show(transcript([input(1, 'Hi')], [running], running), { modelLoading: true })

    push(frame('prompt.progress', { chatId: 'c1', processed: 600, total: 1000 }))

    expect(screen.getByText('Loading tiny…')).toBeInTheDocument()
    expect(screen.queryByText(/Reading context/)).toBeNull()
  })

  describe('search', () => {
    const source = (n: number, title: string, url: string): object => ({
      n,
      title,
      url,
      snippet: '',
      fetched: true
    })
    const searched = (search: object): Wire =>
      transcript([input(1, 'Hi'), answer(2, { search: search as TranscriptItem['search'] })])

    it('a finished answer lists its sources under the text, and not what it searched for', () => {
      show(
        searched({
          queries: ['llama news', 'llama release'],
          sources: [
            source(1, 'Alpha', 'https://www.alpha.example/a'),
            source(2, 'Beta', 'https://beta.example')
          ]
        })
      )

      expect(screen.queryByText(/Searched/)).toBeNull()
      expect(screen.queryByText(/llama news/)).toBeNull()
      expect(screen.getByText('Sources:')).toBeInTheDocument()
      const list = screen.getByRole('list', { name: 'Sources' })
      const items = within(list).getAllByRole('listitem')
      expect(items.map((item) => item.textContent)).toEqual(['Alpha — alpha.example', 'Beta — beta.example'])
      expect(within(list).getByRole('link', { name: 'Alpha' })).toHaveAttribute(
        'href',
        'https://www.alpha.example/a'
      )
      expect(within(list).getByRole('link', { name: 'Beta' })).toHaveAttribute('href', 'https://beta.example')
      const text = screen.getByText('An answer')
      expect(text.compareDocumentPosition(list) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    })

    it('a source with no title shows its site instead', () => {
      show(searched({ queries: ['q'], sources: [source(1, '', 'https://www.alpha.example/a')] }))

      expect(screen.getByRole('link', { name: 'alpha.example' })).toHaveAttribute(
        'href',
        'https://www.alpha.example/a'
      )
    })

    it('a failed search says so under the answer and shows no list', () => {
      show(searched({ queries: [], sources: [], failed: 'Brave Search refused the key.' }))

      const note = screen.getByText('Search failed: Brave Search refused the key. Answered without it.')
      expect(
        screen.getByText('An answer').compareDocumentPosition(note) & Node.DOCUMENT_POSITION_FOLLOWING
      ).toBeTruthy()
      expect(screen.queryByRole('list', { name: 'Sources' })).toBeNull()
    })

    it('no sources shows no list', () => {
      show(searched({ queries: ['q'], sources: [] }))

      expect(screen.queryByText('Sources:')).toBeNull()
      expect(screen.queryByRole('list', { name: 'Sources' })).toBeNull()
    })

    it('links in the text only the pages the search found', () => {
      show(
        transcript([
          input(1, 'Hi'),
          answer(2, {
            parts: [
              { kind: 'text', text: 'See [real](https://alpha.example/a) and [fake](https://fake.example).' }
            ],
            search: {
              queries: ['q'],
              sources: [source(1, 'Alpha', 'https://alpha.example/a')]
            } as TranscriptItem['search']
          })
        ])
      )

      expect(screen.getByRole('link', { name: 'real' })).toHaveAttribute('href', 'https://alpha.example/a')
      expect(screen.queryByRole('link', { name: 'fake' })).toBeNull()
    })

    it('a javascript: source is not a link', () => {
      show(searched({ queries: ['q'], sources: [source(1, 'Bad', 'javascript:alert(1)')] }))

      expect(screen.queryByRole('link', { name: 'Bad' })).toBeNull()
      expect(within(screen.getByRole('list', { name: 'Sources' })).getByText('Bad')).toBeInTheDocument()
    })

    it('live: shows each stage, then the text, keeping the sources for the finished answer', () => {
      const running = run({ state: 'running' })
      const { push } = show(transcript([input(1, 'Hi')], [running], running))

      push(frame('search.progress', { chatId: 'c1', stage: 'queries' }))
      expect(screen.getByText('Writing searches…')).toBeInTheDocument()
      push(frame('search.progress', { chatId: 'c1', stage: 'searching' }))
      expect(screen.getByText('Searching…')).toBeInTheDocument()
      push(frame('search.progress', { chatId: 'c1', stage: 'reading', pages: 3 }))
      expect(screen.getByText('Reading 3 pages…')).toBeInTheDocument()

      push(
        frame('search.completed', {
          chatId: 'c1',
          inputSeq: 1,
          queries: ['q'],
          sources: [source(1, 'Alpha', 'https://alpha.example')]
        })
      )
      expect(screen.queryByText('Reading 3 pages…')).toBeNull()
      expect(screen.queryByText(/Searched/)).toBeNull()
      expect(screen.queryByRole('list', { name: 'Sources' })).toBeNull()

      push(frame('message.delta', { text: 'Hello', n: 1 }))
      expect(screen.getByText('Hello')).toBeInTheDocument()
      expect(screen.queryByRole('list', { name: 'Sources' })).toBeNull()
    })

    it('live: the model loading line wins over the search line', () => {
      const running = run({ state: 'running' })
      const { push } = show(transcript([input(1, 'Hi')], [running], running), { modelLoading: true })

      push(frame('search.progress', { chatId: 'c1', stage: 'searching' }))

      expect(screen.getByText('Loading tiny…')).toBeInTheDocument()
      expect(screen.queryByText('Searching…')).toBeNull()
    })
  })

  it('copies only the text of an answer', async () => {
    show(
      transcript([
        input(1, 'Hi'),
        answer(2, {
          parts: [
            { kind: 'reasoning', text: 'secret' },
            { kind: 'text', text: 'Hello ' },
            { kind: 'text', text: 'world' }
          ]
        })
      ])
    )

    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Copy answer' }))
    })

    expect(writeText).toHaveBeenCalledWith('Hello world')
  })

  it('hints an idle Edit by its name, without a description', async () => {
    show(transcript([input(1, 'A'), answer(2)]))
    const edit = screen.getByRole('button', { name: 'Edit message' })

    expect(await showHint(edit)).toHaveTextContent(/^Edit$/)
    expect(edit).not.toHaveAttribute('aria-description')
  })

  it('keeps the Copy hint open after a click and reads Copied', async () => {
    show(transcript([input(1, 'A'), answer(2, { parts: [{ kind: 'text', text: 'Hello' }] })]))
    const copy = screen.getByRole('button', { name: 'Copy answer' })
    await showHint(copy)

    await act(async () => {
      fireEvent.click(copy)
    })

    await waitFor(() => expect(hintShown()).toHaveTextContent('Copied'))
  })

  it('shows the speed with the full stats line as its hint, and nothing for no speed', () => {
    show(
      transcript([
        input(1, 'A'),
        answer(2),
        input(3, 'B'),
        answer(4, { stats: stats({ exact: false, tokensPerSecond: 0, durationMs: 1200 }) })
      ])
    )

    const speed = screen.getByText('38 tok/s')
    expect(speed).toHaveAttribute('aria-description', '38 tok/s · 412 in · 286 out · 7.5 s')
    expect(speed).not.toHaveAttribute('title')
    expect(screen.getAllByText(/tok\/s/)).toHaveLength(1)
  })

  it.each([
    ['the last idle answer', 'Copy answer', 4, ['Copy answer', 'Regenerate answer', 'Branch from here']],
    ['an earlier answer', 'Copy answer', 2, ['Copy answer', 'Branch from here']]
  ])('gives %s its actions', (_name, _first, seq, names) => {
    show(transcript([input(1, 'A'), answer(2), input(3, 'B'), answer(4)]))
    const copies = screen.getAllByRole('button', { name: 'Copy answer' })
    expect(copies).toHaveLength(2)
    const row = copies[seq === 4 ? 1 : 0].parentElement as HTMLElement
    expect(
      within(row)
        .getAllByRole('button')
        .map((button) => button.getAttribute('aria-label'))
    ).toEqual(names)
    expect(within(row).getAllByText('38 tok/s')).toHaveLength(1)
  })

  it('gives each input that starts a run Edit, and an input queued into a run Copy only', () => {
    show(
      transcript(
        [input(1, 'A'), answer(2), input(3, 'B'), answer(4), input(5, 'C', 'r2'), answer(6, {}, 'r2')],
        [run(), run({ id: 'r2' })]
      )
    )
    const rows = screen
      .getAllByRole('button', { name: 'Copy message' })
      .map((button) => button.parentElement as HTMLElement)
    expect(rows).toHaveLength(3)
    expect(within(rows[0]).getByRole('button', { name: 'Edit message' })).toBeInTheDocument()
    expect(within(rows[1]).queryByRole('button', { name: 'Edit message' })).toBeNull()
    expect(within(rows[2]).getByRole('button', { name: 'Edit message' })).toBeInTheDocument()
  })

  it("shows each input's and answer's age, and the full date as its hint", () => {
    const now = new Date('2026-06-01T12:00:00Z').getTime()
    vi.useFakeTimers({ toFake: ['Date', 'requestAnimationFrame', 'cancelAnimationFrame'] })
    vi.setSystemTime(now)
    const inputTime = now - 5 * 60_000
    const answerTime = now - 30_000
    show(transcript([{ ...input(1, 'Hi'), time: inputTime }, answer(2, { time: answerTime })]))

    const five = screen.getByText('5 minutes ago')
    const justNow = screen.getByText('just now')
    expect(five.tagName).toBe('TIME')
    expect(five).toHaveAttribute('aria-description', fullTime(inputTime))
    expect(justNow).toHaveAttribute('aria-description', fullTime(answerTime))
    expect(five).not.toHaveAttribute('title')
    expect(justNow).not.toHaveAttribute('title')
  })

  it('updates the age once a minute', () => {
    const now = new Date('2026-06-01T12:00:00Z').getTime()
    vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval', 'requestAnimationFrame'] })
    vi.setSystemTime(now)
    show(transcript([input(1, 'Hi'), answer(2, { time: now })]))
    expect(screen.getByText('just now')).toBeInTheDocument()

    act(() => {
      vi.advanceTimersByTime(60_000)
    })
    expect(screen.getByText('1 minute ago')).toBeInTheDocument()
  })

  it('shows Copy on every message without hover', () => {
    show(transcript([input(1, 'Hi'), answer(2)]))

    expect(screen.getByRole('button', { name: 'Copy answer' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Copy message' })).toBeVisible()
  })

  it('copies the input text and names the button Copied for 1.5 s', async () => {
    show(transcript([input(1, 'Hello there')]))
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout', 'requestAnimationFrame', 'cancelAnimationFrame']
    })

    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Copy message' }))
    })
    expect(writeText).toHaveBeenCalledWith('Hello there')
    expect(screen.getByRole('button', { name: 'Copied' })).toBeInTheDocument()

    act(() => {
      vi.advanceTimersByTime(1499)
    })
    expect(screen.getByRole('button', { name: 'Copied' })).toBeInTheDocument()
    act(() => {
      vi.advanceTimersByTime(1)
    })
    expect(screen.getByRole('button', { name: 'Copy message' })).toBeInTheDocument()
  })

  it('ends a stopped partial answer with "Stopped", but not a failed one', () => {
    const { unmount } = show(
      transcript([input(1, 'Hi'), answer(2, { partial: true })], [run({ state: 'stopped' })])
    )
    expect(screen.getByText('Stopped')).toBeInTheDocument()
    unmount()

    show(
      transcript(
        [input(1, 'Hi'), answer(2, { partial: true, failed: true })],
        [run({ state: 'failed', error: { code: 'backend_failed', message: 'The model stopped answering.' } })]
      )
    )
    expect(screen.queryByText('Stopped')).toBeNull()
  })

  it('shows what a summary saved and opens to its text', () => {
    show(
      transcript([
        summary(1, { tokensBefore: 18637, tokensAfter: 2150, text: 'The **gist**' }),
        input(2, 'Hi')
      ])
    )

    const line = screen.getByRole('button', { name: 'Earlier messages summarised · 18k → 2.1k tokens' })
    expect(line).toHaveAttribute('aria-expanded', 'false')
    fireEvent.click(line)
    expect(line).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByText('gist')).toBeInTheDocument()
    fireEvent.click(line)
    expect(line).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByText('gist')).toBeNull()
  })

  it('shows the focus above the summary text when the line is opened', () => {
    show(transcript([summary(1, { text: 'The **gist**', focus: 'dates' }), input(2, 'Hi')]))
    expect(screen.queryByText('Focus: dates')).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: /Earlier messages summarised/ }))

    const focus = screen.getByText('Focus: dates')
    expect(focus.compareDocumentPosition(screen.getByText('gist'))).toBe(Node.DOCUMENT_POSITION_FOLLOWING)
  })

  it('shows no focus line for a summary without a focus', () => {
    show(transcript([summary(1, { text: 'The **gist**' }), input(2, 'Hi')]))

    fireEvent.click(screen.getByRole('button', { name: /Earlier messages summarised/ }))

    expect(screen.getByText('gist')).toBeInTheDocument()
    expect(screen.queryByText(/Focus:/)).toBeNull()
  })

  it('reads just "Earlier messages summarised" for a summary without token numbers', () => {
    show(transcript([summary(1), input(2, 'Hi')]))

    expect(screen.getByRole('button', { name: 'Earlier messages summarised' })).toBeInTheDocument()
  })

  it('says "Summarising earlier messages…" while a compact run has no summary', () => {
    const compacting = run({ id: 'r2', state: 'running', action: 'compact' })
    show(
      transcript([input(1, 'Hi'), answer(2), request(3, 'pending', 'r2')], [run(), compacting], compacting)
    )

    expect(screen.getByText('Summarising earlier messages…')).toBeInTheDocument()
  })

  it('keeps Regenerate on the last answer after a compact-only run', () => {
    const compact = run({ id: 'r2', action: 'compact' })
    show(transcript([input(1, 'Hi'), answer(2), summary(3, { runId: 'r2' })], [run(), compact]))

    expect(screen.getByRole('button', { name: 'Regenerate answer' })).toBeInTheDocument()
  })

  it('shows a failed compact request without Retry, and the answer before it keeps Regenerate', () => {
    const error = { code: 'summary_failed', message: "The earlier messages couldn't be summarised." }
    const failed = run({ id: 'r2', action: 'compact', state: 'failed', error })
    show(transcript([input(1, 'Hi'), answer(2), request(3, 'failed', 'r2', { error })], [run(), failed]))

    expect(screen.getByText("The earlier messages couldn't be summarised.")).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Regenerate answer' })).toBeInTheDocument()
  })

  it('offers Continue for an interrupted run and model settings only for failures they fix', () => {
    const paused = run({ state: 'interrupted' })
    const first = show(transcript([input(1, 'Hi')], [paused], paused))
    expect(screen.getByText('Cut off when OpenVatra stopped')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    expect(first.onContinue).toHaveBeenCalledWith('r1')
    first.unmount()

    const loadFailed = show(
      transcript(
        [input(1, 'Hi')],
        [run({ state: 'failed', error: { code: 'model_load_failed', message: 'The model could not load.' } })]
      )
    )
    expect(screen.getByText('The model could not load.')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Open model settings' }))
    expect(loadFailed.onOpenModelSettings).toHaveBeenCalled()
    loadFailed.unmount()

    show(
      transcript(
        [input(1, 'Hi')],
        [run({ state: 'failed', error: { code: 'backend_failed', message: 'The model stopped answering.' } })]
      )
    )
    expect(screen.getByText('The model stopped answering.')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Open model settings' })).toBeNull()
  })

  it('offers Regenerate under the last answer only, and not while a run is active', () => {
    const two = [input(1, 'A'), answer(2), input(3, 'B'), answer(4)]
    const idle = show(transcript(two))
    expect(screen.getAllByRole('button', { name: 'Regenerate answer' })).toHaveLength(1)
    fireEvent.click(screen.getByRole('button', { name: 'Regenerate answer' }))
    expect(idle.onRegenerate).toHaveBeenCalled()
    idle.unmount()

    const running = run({ state: 'running' })
    show(transcript([...two, input(5, 'C')], [running], running))
    expect(screen.queryByRole('button', { name: 'Regenerate answer' })).toBeNull()
    const edit = screen.getByRole('button', { name: 'Edit message' })
    expect(edit).toHaveAttribute('aria-disabled', 'true')
    expect(edit).toHaveAttribute('aria-description', 'Stop the answer first')
    expect(edit).not.toHaveAttribute('title')
    fireEvent.click(edit)
    expect(screen.queryByRole('textbox', { name: 'Edit message' })).toBeNull()
  })

  it('offers Retry, not Regenerate, for a failed last turn', () => {
    const failed = show(
      transcript(
        [input(1, 'Hi'), answer(2, { partial: true, failed: true })],
        [run({ state: 'failed', error: { code: 'backend_failed', message: 'The model stopped answering.' } })]
      )
    )

    expect(screen.queryByRole('button', { name: 'Regenerate answer' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(failed.onRegenerate).toHaveBeenCalled()
  })

  describe('a quoted message', () => {
    const quoted = (): Wire =>
      transcript([{ ...input(1, 'Explain'), quotes: [{ text: 'line one\nline two' }] }, answer(2)])

    it('shows its quote above the text, clamped until clicked', () => {
      show(quoted())
      const quote = screen.getByRole('button', { name: /line one/ })
      expect(quote).toHaveAttribute('aria-expanded', 'false')
      fireEvent.click(quote)
      expect(quote).toHaveAttribute('aria-expanded', 'true')
      expect(screen.getByText('Explain')).toBeInTheDocument()
    })

    it('a reply shows under its quote, and a blank text shows no text element', () => {
      show(transcript([{ ...input(1, ' '), quotes: [{ text: 'q', reply: 'my reply' }] }, answer(2)]))
      const reply = screen.getByText('my reply')
      expect(reply).not.toHaveAttribute('data-quote')
      // The bubble holds the quote and the reply, and no text element.
      expect(reply.closest('.bg-bubble')?.querySelector('[data-quote]')).toBeNull()
    })

    it('Copy message of a blank text copies the replies', () => {
      show(
        transcript([
          {
            ...input(1, ''),
            quotes: [{ text: 'a', reply: 'one' }, { text: 'b' }, { text: 'c', reply: 'two' }]
          },
          answer(2)
        ])
      )
      fireEvent.click(screen.getByRole('button', { name: 'Copy message' }))
      expect(writeText).toHaveBeenCalledWith('one\n\ntwo')
    })

    it('Edit sends a blank text with a replied quote', async () => {
      const shown = show(transcript([{ ...input(1, ''), quotes: [{ text: 'q', reply: 'why' }] }, answer(2)]))
      fireEvent.click(screen.getByRole('button', { name: 'Edit message' }))
      fireEvent.click(screen.getByRole('button', { name: 'Send' }))
      expect(shown.onEdit).toHaveBeenCalledWith('r1', '', [{ text: 'q', reply: 'why' }], [])
      await waitFor(() => expect(screen.queryByRole('textbox', { name: 'Edit message' })).toBeNull())
    })

    it('Copy message copies the text without the quote', () => {
      show(quoted())
      fireEvent.click(screen.getByRole('button', { name: 'Copy message' }))
      expect(writeText).toHaveBeenCalledWith('Explain')
    })

    it('Edit shows the quote, and Send passes it', async () => {
      const shown = show(quoted())
      fireEvent.click(screen.getByRole('button', { name: 'Edit message' }))
      expect(screen.getByRole('button', { name: 'Remove quote' })).toBeInTheDocument()
      fireEvent.click(screen.getByRole('button', { name: 'Send' }))
      expect(shown.onEdit).toHaveBeenCalledWith('r1', 'Explain', [{ text: 'line one\nline two' }], [])
      await waitFor(() => expect(screen.queryByRole('textbox', { name: 'Edit message' })).toBeNull())
    })

    it('Remove quote in the editor sends without it', async () => {
      const shown = show(quoted())
      fireEvent.click(screen.getByRole('button', { name: 'Edit message' }))
      fireEvent.click(screen.getByRole('button', { name: 'Remove quote' }))
      fireEvent.click(screen.getByRole('button', { name: 'Send' }))
      expect(shown.onEdit).toHaveBeenCalledWith('r1', 'Explain', [], [])
      await waitFor(() => expect(screen.queryByRole('textbox', { name: 'Edit message' })).toBeNull())
    })
  })

  describe('a message with two quotes', () => {
    const two = (): Wire =>
      transcript([{ ...input(1, 'Explain'), quotes: [{ text: 'first' }, { text: 'second' }] }, answer(2)])

    it('two quotes in a bubble are two blocks, in order', () => {
      show(two())
      const blocks = screen.getAllByRole('button', { name: /first|second/ })
      expect(blocks.map((b) => b.textContent)).toEqual(['first', 'second'])
    })

    it('removing one of two quotes in the editor sends the other', async () => {
      const shown = show(two())
      fireEvent.click(screen.getByRole('button', { name: 'Edit message' }))
      fireEvent.click(screen.getAllByRole('button', { name: 'Remove quote' })[0]!)
      fireEvent.click(screen.getByRole('button', { name: 'Send' }))
      expect(shown.onEdit).toHaveBeenCalledWith('r1', 'Explain', [{ text: 'second' }], [])
      await waitFor(() => expect(screen.queryByRole('textbox', { name: 'Edit message' })).toBeNull())
    })
  })

  describe('editing the last message', () => {
    const two = (): Wire => transcript([input(1, 'B'), answer(2)])
    const editor = (): HTMLElement => screen.getByRole('textbox', { name: 'Edit message' })

    it('Esc restores the bubble', () => {
      show(two())
      fireEvent.click(screen.getByRole('button', { name: 'Edit message' }))
      expect(editor()).toHaveValue('B')
      expect(editor()).toHaveFocus()
      fireEvent.keyDown(editor(), { key: 'Escape' })

      expect(screen.queryByRole('textbox', { name: 'Edit message' })).toBeNull()
      expect(screen.getByText('B')).toBeInTheDocument()
    })

    it('sends the new text with Enter, closes on success, and sends nothing when empty', async () => {
      const shown = show(two())
      fireEvent.click(screen.getByRole('button', { name: 'Edit message' }))

      fireEvent.change(editor(), { target: { value: '  ' } })
      fireEvent.keyDown(editor(), { key: 'Enter' })
      expect(shown.onEdit).not.toHaveBeenCalled()

      fireEvent.change(editor(), { target: { value: 'B2' } })
      fireEvent.keyDown(editor(), { key: 'Enter', shiftKey: true })
      expect(shown.onEdit).not.toHaveBeenCalled()
      fireEvent.keyDown(editor(), { key: 'Enter' })

      expect(shown.onEdit).toHaveBeenCalledWith('r1', 'B2', [], [])
      await waitFor(() => expect(screen.queryByRole('textbox', { name: 'Edit message' })).toBeNull())
    })

    it('stays open with its text when sending fails', async () => {
      const onEdit = vi
        .fn<(runId: string, text: string, quotes: Quote[], attachments: string[]) => Promise<void>>()
        .mockRejectedValue(new Error('no'))
      show(two(), { onEdit })
      fireEvent.click(screen.getByRole('button', { name: 'Edit message' }))
      fireEvent.change(editor(), { target: { value: 'B2' } })

      fireEvent.click(screen.getByRole('button', { name: 'Send' }))

      await waitFor(() => expect(editor()).not.toBeDisabled())
      expect(editor()).toHaveValue('B2')
    })
  })

  describe('editing any message that starts a run', () => {
    const twoRuns = (): Wire =>
      transcript(
        [input(1, 'A'), answer(2), input(3, 'C', 'r2'), answer(4, {}, 'r2')],
        [run(), run({ id: 'r2' })]
      )
    const editor = (): HTMLElement => screen.getByRole('textbox', { name: 'Edit message' })

    it('editing an earlier message says how many messages go, and sends with its run', async () => {
      const shown = show(twoRuns())
      fireEvent.click(screen.getAllByRole('button', { name: 'Edit message' })[0])
      expect(screen.getByText('Sending removes the 3 messages after it.')).toBeInTheDocument()

      fireEvent.change(editor(), { target: { value: 'A2' } })
      fireEvent.keyDown(editor(), { key: 'Enter' })

      expect(shown.onEdit).toHaveBeenCalledWith('r1', 'A2', [], [])
      await waitFor(() => expect(screen.queryByRole('textbox', { name: 'Edit message' })).toBeNull())
    })

    it("the last message's editor says the one answer after it goes, and an unanswered one says nothing", () => {
      const answered = show(transcript([input(1, 'A'), answer(2)]))
      fireEvent.click(screen.getByRole('button', { name: 'Edit message' }))
      expect(screen.getByText('Sending removes the message after it.')).toBeInTheDocument()
      answered.unmount()

      show(
        transcript(
          [input(1, 'A')],
          [run({ state: 'failed', error: { code: 'backend_failed', message: 'It stopped.' } })]
        )
      )
      fireEvent.click(screen.getByRole('button', { name: 'Edit message' }))
      expect(screen.queryByText(/Sending removes/)).toBeNull()
    })

    it('one editor at a time', () => {
      show(twoRuns())
      fireEvent.click(screen.getAllByRole('button', { name: 'Edit message' })[0])
      fireEvent.click(screen.getAllByRole('button', { name: 'Edit message' })[0])

      expect(screen.getAllByRole('textbox', { name: 'Edit message' })).toHaveLength(1)
      expect(editor()).toHaveValue('C')
    })
  })

  describe('a message with files', () => {
    const notes: Attachment = {
      id: 'a1',
      kind: 'text',
      mime: 'text/markdown',
      name: 'notes.md',
      size: 2048,
      tokens: 512
    }
    const photo: Attachment = {
      id: 'p1',
      kind: 'image',
      mime: 'image/png',
      name: 'photo.png',
      size: 4096,
      tokens: 768
    }
    const withFiles = (text: string, files = [notes]): Wire =>
      transcript([{ ...input(1, text), attachments: files }, answer(2)])

    it('lists the files by name above the text', () => {
      show(withFiles('Read this'))
      const list = screen.getByRole('list', { name: 'Attached files' })
      expect(within(list).getByText('notes.md')).toBeInTheDocument()
      expect(within(list).queryByText('2 KB')).toBeNull()
      expect(screen.getByText('Read this')).toHaveAttribute('data-quote')
      expect(list.closest('[data-quote]')).toBeNull()
      expect(
        list.compareDocumentPosition(screen.getByText('Read this')) & Node.DOCUMENT_POSITION_FOLLOWING
      ).toBeTruthy()
    })

    it('a files-only message shows no text block', () => {
      const shown = show(withFiles(''))
      const message = shown.container.querySelector('[data-entry="seq:1"]')
      expect(message?.querySelector('[data-quote]')).toBeNull()
      expect(message?.querySelector('.bg-bubble')).toBeNull()
      expect(screen.getByRole('list', { name: 'Attached files' })).toBeInTheDocument()
    })

    it('opens a preview with the text, and Esc closes it', async () => {
      const shown = show(withFiles('Read this'))
      shown.coreHttp.respond('GET', '/api/attachments/a1/content', () => ({ status: 200, body: '# Notes' }))
      await waitFor(() => expect(shown.store.getState().coreConnection).not.toBeNull())
      fireEvent.click(screen.getByRole('button', { name: 'Preview notes.md' }))
      const dialog = await screen.findByRole('dialog', { name: 'notes.md' })
      expect(within(dialog).getByText('2 KB')).toBeInTheDocument()
      expect(within(dialog).queryByText(/tokens/)).toBeNull()
      expect(await within(dialog).findByText('# Notes')).toBeInTheDocument()
      fireEvent.keyDown(dialog, { key: 'Escape' })
      await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    })

    it("says so when the file can't be loaded", async () => {
      const shown = show(withFiles('Read this'))
      shown.coreHttp.respond('GET', '/api/attachments/a1/content', () => ({
        status: 404,
        body: { error: 'not_found', message: 'gone' }
      }))
      await waitFor(() => expect(shown.store.getState().coreConnection).not.toBeNull())
      fireEvent.click(screen.getByRole('button', { name: 'Preview notes.md' }))
      expect(await screen.findByText("Couldn't load this file.")).toBeInTheDocument()
    })

    describe('editing it', () => {
      const two = [notes, { ...notes, id: 'a2', name: 'b.txt' }]

      it('shows the files with a remove button, and Send keeps the others', async () => {
        const shown = show(withFiles('Read these', two))
        fireEvent.click(screen.getByRole('button', { name: 'Edit message' }))
        const list = screen.getByRole('list', { name: 'Attached files' })
        expect(within(list).getAllByRole('listitem')).toHaveLength(2)

        fireEvent.click(screen.getByRole('button', { name: 'Remove notes.md' }))
        fireEvent.click(screen.getByRole('button', { name: 'Send' }))
        expect(shown.onEdit).toHaveBeenCalledWith('r1', 'Read these', [], ['a2'])
        await waitFor(() => expect(screen.queryByRole('textbox', { name: 'Edit message' })).toBeNull())
      })

      it('a files-only message is sendable with blank text', () => {
        const shown = show(withFiles(''))
        fireEvent.click(screen.getByRole('button', { name: 'Edit message' }))
        fireEvent.click(screen.getByRole('button', { name: 'Send' }))
        expect(shown.onEdit).toHaveBeenCalledWith('r1', '', [], ['a1'])
      })

      it("a files-only message isn't sendable after its only file is removed", () => {
        const shown = show(withFiles(''))
        fireEvent.click(screen.getByRole('button', { name: 'Edit message' }))
        fireEvent.click(screen.getByRole('button', { name: 'Remove notes.md' }))
        fireEvent.click(screen.getByRole('button', { name: 'Send' }))
        expect(shown.onEdit).not.toHaveBeenCalled()
      })
    })

    it('Copy message of a files-only message copies the names', () => {
      show(withFiles('', [notes, { ...notes, id: 'a2', name: 'b.txt' }]))
      fireEvent.click(screen.getByRole('button', { name: 'Copy message' }))
      expect(writeText).toHaveBeenCalledWith('notes.md\nb.txt')
    })

    describe('an image', () => {
      // A Node Blob: the fake core can send only that kind (jsdom's Blob would arrive as its text).
      const pixels = (): NodeBlob => new NodeBlob([new Uint8Array([137, 80, 78, 71])], { type: 'image/png' })

      it('a sent message shows its thumbnail on the chip', async () => {
        const shown = show(withFiles('Look', [photo]))
        shown.coreHttp.respond('GET', '/api/attachments/p1/content', () => ({ status: 200, body: pixels() }))
        await waitFor(() => expect(shown.store.getState().coreConnection).not.toBeNull())
        // The chip asked before core was connected, and a query that failed is only asked again on a new mount.
        fireEvent.click(screen.getByRole('button', { name: 'Edit message' }))
        fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
        const list = screen.getByRole('list', { name: 'Attached files' })
        await waitFor(() =>
          expect(list.querySelector('img')?.getAttribute('src')).toMatch(/^data:image\/png;base64,/)
        )
      })

      it('the Edit box keeps the thumbnail and the remove button', async () => {
        const shown = show(withFiles('Look', [photo]))
        shown.coreHttp.respond('GET', '/api/attachments/p1/content', () => ({ status: 200, body: pixels() }))
        await waitFor(() => expect(shown.store.getState().coreConnection).not.toBeNull())
        fireEvent.click(screen.getByRole('button', { name: 'Edit message' }))
        const list = screen.getByRole('list', { name: 'Attached files' })
        await waitFor(() =>
          expect(list.querySelector('img')?.getAttribute('src')).toMatch(/^data:image\/png;base64,/)
        )
        expect(screen.getByRole('button', { name: 'Remove photo.png' })).toBeInTheDocument()
      })

      it('opens the whole picture in the preview, and Esc closes it', async () => {
        const shown = show(withFiles('Look', [photo]))
        shown.coreHttp.respond('GET', '/api/attachments/p1/content', (request) => ({
          status: 200,
          body: new NodeBlob(
            [new Uint8Array(new URL(request.url).searchParams.has('thumb') ? [1, 2, 3] : [137, 80, 78, 71])],
            { type: 'image/png' }
          )
        }))
        await waitFor(() => expect(shown.store.getState().coreConnection).not.toBeNull())
        fireEvent.click(screen.getByRole('button', { name: 'Preview photo.png' }))
        const dialog = await screen.findByRole('dialog', { name: 'photo.png' })
        expect(within(dialog).getByText('4 KB')).toBeInTheDocument()
        const picture = await within(dialog).findByRole('img', { name: 'photo.png' })
        expect(picture).toHaveAttribute('src', 'data:image/png;base64,iVBORw==')
        fireEvent.keyDown(dialog, { key: 'Escape' })
        await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
      })

      it("says so when the picture can't be loaded", async () => {
        const shown = show(withFiles('Look', [photo]))
        shown.coreHttp.respond('GET', '/api/attachments/p1/content', () => ({
          status: 404,
          body: { error: 'not_found', message: 'gone' }
        }))
        await waitFor(() => expect(shown.store.getState().coreConnection).not.toBeNull())
        fireEvent.click(screen.getByRole('button', { name: 'Preview photo.png' }))
        expect(await screen.findByText("Couldn't load this image.")).toBeInTheDocument()
      })
    })
  })

  describe('branching', () => {
    const branches = (): HTMLElement[] => screen.queryAllByRole('button', { name: 'Branch from here' })

    it('offers Branch under every answer and passes the answer seq', () => {
      const shown = show(
        transcript(
          [input(1, 'A'), answer(2), input(3, 'C', 'r2'), answer(4, {}, 'r2')],
          [run(), run({ id: 'r2' })]
        )
      )

      expect(branches()).toHaveLength(2)
      fireEvent.click(branches()[0])
      expect(shown.onBranch).toHaveBeenCalledWith(2)
    })

    it('offers none under a failed answer, but one under a stopped answer', () => {
      const failed = show(
        transcript(
          [input(1, 'Hi'), answer(2, { partial: true, failed: true })],
          [
            run({
              state: 'failed',
              error: { code: 'backend_failed', message: 'The model stopped answering.' }
            })
          ]
        )
      )
      expect(branches()).toHaveLength(0)
      failed.unmount()

      show(transcript([input(1, 'Hi'), answer(2, { partial: true })]))
      expect(branches()).toHaveLength(1)
    })

    it('keeps Branch on the earlier answer while a run is answering, and none on the live one', () => {
      const running = run({ id: 'r2', state: 'running' })
      show(transcript([input(1, 'A'), answer(2), input(3, 'B', 'r2')], [run(), running], running))

      expect(branches()).toHaveLength(1)
    })
  })

  describe('rewinding', () => {
    const twoRuns = (): Wire =>
      transcript(
        [input(1, 'A'), answer(2), input(3, 'C', 'r2'), answer(4, {}, 'r2')],
        [run(), run({ id: 'r2' })]
      )
    const rewinds = (): HTMLElement[] => screen.getAllByRole('button', { name: 'Rewind message' })

    it('rewinds on the click, with no confirm', async () => {
      const shown = show(twoRuns())

      fireEvent.click(rewinds()[1])

      expect(shown.onRewind).toHaveBeenCalledWith('r2')
      expect(screen.queryByRole('dialog')).toBeNull()
      await waitFor(() => expect(rewinds()[1]).not.toBeDisabled())
    })

    it('is disabled while its rewind is pending', async () => {
      let finish = (): void => undefined
      const onRewind = vi.fn<(runId: string) => Promise<void>>(
        () => new Promise<void>((resolve) => (finish = resolve))
      )
      show(twoRuns(), { onRewind })

      fireEvent.click(rewinds()[0])
      expect(rewinds()[0]).toBeDisabled()
      fireEvent.click(rewinds()[0])
      expect(onRewind).toHaveBeenCalledTimes(1)

      finish()
      await waitFor(() => expect(rewinds()[0]).not.toBeDisabled())
    })

    it('waits while the chat answers', () => {
      const running = run({ state: 'running' })
      const shown = show(transcript([input(1, 'A'), input(2, 'B')], [running], running))

      const rewind = screen.getByRole('button', { name: 'Rewind message' })
      expect(rewind).toHaveAttribute('aria-disabled', 'true')
      expect(rewind).toHaveAttribute('aria-description', 'Stop the answer first')
      expect(rewind).not.toHaveAttribute('title')
      fireEvent.click(rewind)
      expect(shown.onRewind).not.toHaveBeenCalled()
    })

    it('an input queued into a run has no Rewind', () => {
      show(transcript([input(1, 'A'), answer(2), input(3, 'B'), answer(4)]))

      expect(rewinds()).toHaveLength(1)
    })
  })
})

describe('Transcript of a long chat', () => {
  // Eight turns of about 3,000 characters each: the window holds three of them.
  const turns = Array.from({ length: 8 }, (_, index) => index + 1)
  const long = transcript(
    turns.flatMap((n) => [
      input(n * 2 - 1, `Question ${n}`, `r${n}`),
      answer(n * 2, { parts: [{ kind: 'text', text: `Answer ${n} ` + 'word '.repeat(600) }] }, `r${n}`)
    ]),
    turns.map((n) => run({ id: `r${n}`, seq: n * 2 }))
  )
  const questions = (): string[] =>
    screen.queryAllByText(/^Question \d$/).map((bubble) => bubble.textContent ?? '')

  let nearTop = (): void => {}
  beforeEach(() => {
    vi.stubGlobal(
      'IntersectionObserver',
      class {
        constructor(private readonly callback: IntersectionObserverCallback) {}
        observe(): void {
          nearTop = () =>
            act(() => this.callback([{ isIntersecting: true } as IntersectionObserverEntry], this as never))
        }
        disconnect = vi.fn()
        unobserve = vi.fn()
        takeRecords(): IntersectionObserverEntry[] {
          return []
        }
      }
    )
  })

  it('renders the first question and every turn after it when its key is revealed', () => {
    show(long, { reveal: 'seq:1' })

    expect(questions()).toHaveLength(8)
    expect(questions()[0]).toBe('Question 1')
  })

  it('renders the same questions when the revealed key is already in the window', () => {
    show(long, { reveal: 'seq:13' })

    expect(questions()).toEqual(['Question 6', 'Question 7', 'Question 8'])
  })

  it('marks each entry with its key and an input bubble and a finished answer for find', () => {
    const { container } = show(long)

    expect(container.querySelector('[data-entry="seq:15"]')).not.toBeNull()
    expect(screen.getByText('Question 8').closest('[data-find]')).not.toBeNull()
    expect(container.querySelectorAll('[data-entry="seq:16"] [data-find]')).toHaveLength(1)
  })

  it('renders only its latest turns at first', () => {
    show(long)

    expect(questions()).toEqual(['Question 6', 'Question 7', 'Question 8'])
  })

  it('mounts the turns before them near the top, keeping the distance from the end', () => {
    // Each rendered turn is 500px tall; the reader is 300px down from the top.
    const box = document.createElement('div')
    let top = 300
    Object.defineProperty(box, 'scrollHeight', { get: () => questions().length * 500 })
    Object.defineProperty(box, 'scrollTop', { get: () => top, set: (value: number) => (top = value) })
    show(long, { scroller: { current: box } })

    nearTop()

    expect(questions()).toEqual([
      'Question 3',
      'Question 4',
      'Question 5',
      'Question 6',
      'Question 7',
      'Question 8'
    ])
    // 1,200px from the end before, so 1,800px down in the taller content.
    expect(top).toBe(1800)
    nearTop()
    expect(questions()).toHaveLength(8)
  })

  it('edits an earlier message once it is shown', () => {
    show(long)
    nearTop()

    const bubble = screen.getByText('Question 4').closest('.flex-col') as HTMLElement
    fireEvent.click(within(bubble).getByRole('button', { name: 'Edit message' }))

    expect(screen.getByRole('textbox', { name: 'Edit message' })).toHaveValue('Question 4')
  })

  it('shows the header only once the first entry is reached', () => {
    show(long, { header: <p>Branched from Original</p> })
    expect(screen.queryByText('Branched from Original')).toBeNull()

    nearTop()
    expect(screen.queryByText('Branched from Original')).toBeNull()
    nearTop()

    const header = screen.getByText('Branched from Original')
    expect(header.compareDocumentPosition(screen.getByText('Question 1'))).toBe(
      Node.DOCUMENT_POSITION_FOLLOWING
    )
  })

  it('renders everything where nothing could load more', () => {
    vi.stubGlobal('IntersectionObserver', undefined)
    show(long)

    expect(questions()).toHaveLength(8)
  })
})
