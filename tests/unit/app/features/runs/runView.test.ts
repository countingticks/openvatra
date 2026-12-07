import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import type { Event, RunSnapshot, SchedState, Transcript, TranscriptItem } from '@app/core/generated'
import {
  answerState,
  applyRunEvent,
  chatIdOf,
  compactable,
  emptyTranscript,
  estimateTokens,
  firstInputs,
  lastAnswerSeq,
  messagesAfter,
  quotedInput,
  runIdOf,
  runView,
  waitingLine,
  type LiveAnswer,
  type RunView,
  type TranscriptEntry
} from '@app/features/runs'

/** One of core's replay fixtures, numbered as the log would: line i gets seq i + 1. */
function fixture(name: string): Event[] {
  return readFileSync(resolve('core/internal/run/testdata', `${name}.jsonl`), 'utf8')
    .split('\n')
    .filter((line) => line.trim() !== '')
    .map((line, i) => ({ ...(JSON.parse(line) as Event), seq: i + 1, v: 1, time: 0 }))
}

const fold = (events: Event[], from: Transcript = emptyTranscript): Transcript =>
  events.reduce(applyRunEvent, from)

/** Entries reduced to what a reader sees: kind and its words. */
function shown(entries: TranscriptEntry[]): string[] {
  return entries.map((entry) => {
    switch (entry.kind) {
      case 'input':
        return `input ${entry.text.slice(0, 2)}${entry.queued ? ' (queued)' : ''}`
      case 'answer':
        return `answer ${entry.parts.map((part) => part.text).join('|')}`
      case 'notice':
        return entry.notice === 'failed' ? `failed ${entry.error.code}` : 'interrupted'
      default:
        return entry.kind
    }
  })
}

const run = (overrides: Partial<RunSnapshot> = {}): RunSnapshot => ({
  id: 'r1',
  chatId: 'c1',
  state: 'running',
  profile: 'chat',
  model: 'tiny',
  seq: 1,
  error: null,
  ...overrides
})

describe('runView over core replay fixtures', () => {
  it('send_done: the input, then the answer with its reasoning; nothing live', () => {
    const view = runView(fold(fixture('send_done')))

    expect(view.entries).toMatchObject([
      { kind: 'input', text: 'hi', queued: false },
      {
        kind: 'answer',
        parts: [
          { kind: 'reasoning', text: 'think' },
          { kind: 'text', text: 'Hello' }
        ]
      }
    ])
    expect(view.entries.some((entry) => entry.kind === 'live')).toBe(false)
    expect(view.activeRun).toBeNull()
  })

  it('queued_input: each answer follows its own input, though "two" came before "one!"', () => {
    const view = runView(fold(fixture('queued_input')))

    expect(shown(view.entries)).toEqual(['input on', 'answer one!', 'input tw', 'answer two!'])
  })

  it('stop_partial: the answer is partial, not failed, with no notice', () => {
    const view = runView(fold(fixture('stop_partial')))

    expect(view.entries).toMatchObject([{ kind: 'input' }, { kind: 'answer', partial: true, failed: false }])
    expect(view.entries).toHaveLength(2)
  })

  it('fail_midway: the cut-off answer is failed and a failed notice follows', () => {
    const view = runView(fold(fixture('fail_midway')))

    expect(view.entries).toMatchObject([
      { kind: 'input' },
      { kind: 'answer', partial: true, failed: true },
      { kind: 'notice', notice: 'failed', error: { code: 'backend_failed' } }
    ])
  })

  it('interrupted: the input, then an interrupted notice', () => {
    const view = runView(fold(fixture('interrupted')))

    expect(shown(view.entries)).toEqual(['input hi', 'interrupted'])
    expect(view.activeRun?.state).toBe('interrupted')
  })

  it("compact: run4 shows its summary before its input, and the summary sets the context's use", () => {
    const events = fixture('compact')
    const view = runView(fold(events))

    expect(shown(view.entries.filter((entry) => entry.runId === 'run4'))).toEqual([
      'summary',
      'input q4',
      'answer a4'
    ])
    const compaction = events.findIndex((event) => event.type === 'compaction.completed')
    expect(fold(events.slice(0, compaction + 1)).context.used).toBe(819)
  })

  it('compact_now: run5 shows "summarising" until its summary arrives, which sets the context use', () => {
    const events = fixture('compact_now')
    const started = events.findIndex((event) => event.type === 'run.started' && event.stream === 'run:run5')
    const during = runView(fold(events.slice(0, started + 1)))
    const after = fold(events)
    const summary = runView(after).entries.find((entry) => entry.kind === 'summary')

    expect(during.entries.at(-1)).toMatchObject({ kind: 'summarising', runId: 'run5' })
    expect(runView(after).entries.some((entry) => entry.kind === 'summarising')).toBe(false)
    expect(summary).toMatchObject({ tokensBefore: 109, tokensAfter: 87, firstKeptSeq: 14 })
    expect(after.context.used).toBe(87)
  })

  it('overflow_fail: run3 ends with a failed notice and has no answer', () => {
    const view = runView(fold(fixture('overflow_fail')))

    expect(shown(view.entries.filter((entry) => entry.runId === 'run3'))).toEqual([
      'summary',
      'input q3',
      'failed context_exceeded'
    ])
  })

  it('folding a fixture twice gives the same transcript as once', () => {
    const events = fixture('queued_input')

    expect(fold([...events, ...events])).toEqual(fold(events))
  })
})

describe('runView', () => {
  it('puts the live answer under the first unanswered input of the running run, and queues the rest', () => {
    const transcript: Transcript = {
      seq: 4,
      items: [
        { kind: 'input', seq: 1, runId: 'r1', time: 0, text: 'A' },
        { kind: 'answer', seq: 2, runId: 'r1', time: 0, parts: [{ kind: 'text', text: 'a' }] },
        { kind: 'input', seq: 3, runId: 'r1', time: 0, text: 'B' },
        { kind: 'input', seq: 4, runId: 'r1', time: 0, text: 'C' }
      ],
      runs: [run()],
      activeRun: run(),
      context: { used: 0, size: 0, parts: { system: 0, messages: 0, messageCount: 0, search: 0, files: 0 } }
    }

    expect(shown(runView(transcript).entries)).toEqual([
      'input A',
      'answer a',
      'input B',
      'live',
      'input C (queued)'
    ])
  })

  it("input and answer entries carry the item's time", () => {
    const transcript: Transcript = {
      seq: 2,
      items: [
        { kind: 'input', seq: 1, runId: 'r1', time: 1111, text: 'A' },
        { kind: 'answer', seq: 2, runId: 'r1', time: 2222, parts: [{ kind: 'text', text: 'a' }] }
      ],
      runs: [run({ state: 'done' })],
      activeRun: null,
      context: { used: 0, size: 0, parts: { system: 0, messages: 0, messageCount: 0, search: 0, files: 0 } }
    }

    expect(runView(transcript).entries).toMatchObject([
      { kind: 'input', time: 1111 },
      { kind: 'answer', time: 2222 }
    ])
  })

  it('regenerate: the retracted run leaves the transcript and the new run shows', () => {
    const view = runView(fold(fixture('regenerate')))

    expect(shown(view.entries)).toEqual(['input q1', 'answer a1', 'input q2', 'answer a2 again'])
    expect(view.entries.map((entry) => entry.runId)).toEqual(['run1', 'run1', 'run3', 'run3'])
  })

  it('title: after the answer and before run.finished there is no live entry', () => {
    const events = fixture('title')
    const beforeFinish = events.slice(
      0,
      events.findIndex((e) => e.type === 'run.finished')
    )
    const view = runView(fold(beforeFinish))

    expect(view.activeRun).not.toBeNull()
    expect(shown(view.entries)).toEqual(['input Ho', 'answer Lifetimes are scopes.'])
  })
})

describe('firstInputs and messagesAfter', () => {
  const context = {
    used: 0,
    size: 0,
    parts: { system: 0, messages: 0, messageCount: 0, search: 0, files: 0 }
  }
  const text = [{ kind: 'text' as const, text: 'a' }]

  it('the first input of each run is first; an input queued into a run is not', () => {
    const view = runView({
      seq: 3,
      items: [
        { kind: 'input', seq: 1, runId: 'r1', time: 0, text: 'A' },
        { kind: 'input', seq: 2, runId: 'r1', time: 0, text: 'B' },
        { kind: 'input', seq: 3, runId: 'r2', time: 0, text: 'C' }
      ],
      runs: [run({ id: 'r1', state: 'done' }), run({ id: 'r2', state: 'done' })],
      activeRun: null,
      context
    })

    expect(firstInputs(view.entries)).toEqual(new Set(['seq:1', 'seq:3']))
  })

  it('messages after an input count inputs and answers only', () => {
    const failed = run({ id: 'r2', state: 'failed', error: { code: 'boom', message: 'x' } })
    const view = runView({
      seq: 5,
      items: [
        { kind: 'input', seq: 1, runId: 'r1', time: 0, text: 'A' },
        { kind: 'answer', seq: 2, runId: 'r1', time: 0, parts: text },
        { kind: 'summary', seq: 3, runId: 'r2', time: 0, text: 's' },
        { kind: 'input', seq: 4, runId: 'r2', time: 0, text: 'C' },
        { kind: 'answer', seq: 5, runId: 'r2', time: 0, parts: text, partial: true, failed: true }
      ],
      runs: [run({ id: 'r1', state: 'done' }), failed],
      activeRun: null,
      context
    })

    expect(view.entries.map((entry) => entry.kind)).toEqual([
      'input',
      'answer',
      'summary',
      'input',
      'answer',
      'notice'
    ])
    expect(messagesAfter(view.entries, 'seq:1')).toBe(3)
    expect(messagesAfter(view.entries, 'seq:4')).toBe(1)
    expect(messagesAfter(view.entries, 'seq:99')).toBe(0)
  })
})

describe('applyRunEvent', () => {
  const started: Transcript = {
    seq: 3,
    items: [
      { kind: 'input', seq: 2, runId: 'r1', time: 0, text: 'A' },
      { kind: 'answer', seq: 3, runId: 'r1', time: 0, parts: [{ kind: 'text', text: 'a' }], partial: false }
    ],
    runs: [run()],
    activeRun: run(),
    context: { used: 0, size: 0, parts: { system: 0, messages: 0, messageCount: 0, search: 0, files: 0 } }
  }

  it('a failed run.finished after a complete answer leaves that answer not failed', () => {
    const failed = applyRunEvent(started, {
      type: 'run.finished',
      stream: 'run:r1',
      seq: 4,
      v: 1,
      time: 0,
      data: { chatId: 'c1', state: 'failed', error: { code: 'backend_failed', message: 'It stopped.' } }
    })

    expect(runView(failed).entries).toMatchObject([
      { kind: 'input' },
      { kind: 'answer', failed: false },
      { kind: 'notice', notice: 'failed' }
    ])
  })

  it("an input's quote comes from the item, and from input.received", () => {
    const at = (data: object): Event =>
      ({ type: 'input.received', stream: 'run:r1', seq: 4, v: 1, time: 0, data }) as Event
    const item = { kind: 'input', seq: 1, runId: 'r1', time: 0, text: 'A' } as const
    const quote = (t: Transcript): unknown => {
      const found = runView(t).entries.find((e) => e.kind === 'input')
      return found?.kind === 'input' ? found.quotes : undefined
    }
    expect(
      quote({ ...emptyTranscript, items: [{ ...item, quotes: [{ text: 'q' }, { text: 'r' }] }] })
    ).toEqual([{ text: 'q' }, { text: 'r' }])
    expect(quote({ ...emptyTranscript, items: [item] })).toEqual([])
    expect(quote(fold([at({ chatId: 'c1', requestId: 'x', text: 'B', quotes: [{ text: 'q2' }] })]))).toEqual([
      { text: 'q2' }
    ])
    expect(quote(fold([at({ chatId: 'c1', requestId: 'x', text: 'B' })]))).toEqual([])
  })

  it("a quoted input.received adds the blockquote's tokens to the live estimate", () => {
    const at = (data: object): Event =>
      ({ type: 'input.received', stream: 'run:r1', seq: 4, v: 1, time: 0, data }) as Event
    const long = 'a'.repeat(70)
    const plain = fold([at({ chatId: 'c1', requestId: 'x', text: 'B' })]).context.used
    const quoted = fold([at({ chatId: 'c1', requestId: 'x', text: 'B', quotes: [{ text: long }] })]).context
      .used
    expect(plain).toBe(estimateTokens('B'))
    expect(quoted).toBe(estimateTokens(quotedInput('B', [{ text: long }])))
    expect(quoted).toBeGreaterThan(plain)
  })

  it("an input's files come from the item, and from input.received with their tokens in the context", () => {
    const files = [
      { id: 'a1', kind: 'text', mime: 'text/plain', name: 'a.txt', size: 10, tokens: 100 },
      { id: 'a2', kind: 'text', mime: 'text/plain', name: 'b.txt', size: 10, tokens: 50 }
    ] as const
    const at = (data: object): Event =>
      ({ type: 'input.received', stream: 'run:r1', seq: 4, v: 1, time: 0, data }) as Event
    const item = { kind: 'input', seq: 1, runId: 'r1', time: 0, text: 'A' } as const
    const attached = (t: Transcript): unknown => {
      const found = runView(t).entries.find((e) => e.kind === 'input')
      return found?.kind === 'input' ? found.attachments : undefined
    }
    expect(attached({ ...emptyTranscript, items: [{ ...item, attachments: [...files] }] })).toEqual(files)
    expect(attached({ ...emptyTranscript, items: [item] })).toEqual([])

    const folded = fold([at({ chatId: 'c1', requestId: 'x', text: 'B', attachments: [...files] })])
    expect(attached(folded)).toEqual(files)
    expect(folded.context.used).toBe(estimateTokens('B') + 150)
    expect(folded.context.parts.files).toBe(150)
  })

  it("items added from events carry the event's time", () => {
    const at = (type: string, seq: number, time: number, data: object): Event =>
      ({ type, stream: 'run:r1', seq, v: 1, time, data }) as Event
    const stats = { promptTokens: 1, answerTokens: 1, contextSize: 0, exact: true }

    const folded = fold(
      [
        at('input.received', 4, 1000, { chatId: 'c1', requestId: 'x', text: 'B' }),
        at('message.completed', 5, 2000, { chatId: 'c1', parts: [], stats, partial: false }),
        at('compaction.completed', 6, 3000, {
          chatId: 'c1',
          firstKeptSeq: 4,
          summary: 's',
          tokensBefore: 100,
          tokensAfter: 20
        })
      ],
      started
    )

    expect(folded.items.slice(2).map((item) => [item.kind, item.time])).toEqual([
      ['input', 1000],
      ['answer', 2000],
      ['summary', 3000]
    ])
  })

  it('a turn.retracted at or below the transcript seq changes nothing', () => {
    const stale: Event = {
      type: 'turn.retracted',
      stream: 'chat:c1',
      seq: 3,
      v: 1,
      time: 0,
      data: { runId: 'r1' }
    }

    expect(applyRunEvent(started, stale)).toBe(started)
  })

  describe('the context message count', () => {
    const stats = {
      promptTokens: 10,
      answerTokens: 2,
      exact: true,
      tokensPerSecond: 0,
      firstTokenMs: 0,
      durationMs: 0,
      contextSize: 4096,
      reasoningMs: 0
    }
    const base = (count: number, items = started.items): Transcript => ({
      ...started,
      items,
      context: { ...started.context, parts: { ...started.context.parts, messageCount: count } }
    })
    const apply = (
      from: Transcript,
      type: string,
      seq: number,
      data: object,
      stream = 'run:r1'
    ): Transcript => applyRunEvent(from, { type, stream, seq, v: 1, time: 0, data } as Event)
    const count = (transcript: Transcript): number => transcript.context.parts.messageCount

    it('input.received adds one', () => {
      expect(count(apply(base(2), 'input.received', 4, { chatId: 'c1', requestId: 'x', text: 'B' }))).toBe(3)
    })

    describe('search', () => {
      const search = { queries: ['q'], sources: [] }
      const done = (partial: boolean): Transcript =>
        apply(base(1), 'message.completed', 4, {
          chatId: 'c1',
          parts: [
            { kind: 'search', text: '', search },
            { kind: 'text', text: 'Hi' }
          ],
          stats,
          partial
        })

      it('message.completed moves its search part onto the item, leaving the text part', () => {
        const item = done(false).items.at(-1)

        expect(item?.search).toEqual(search)
        expect(item?.parts).toEqual([{ kind: 'text', text: 'Hi' }])
      })

      it('a stopped answer keeps its search the same way', () => {
        const item = done(true).items.at(-1)

        expect(item).toMatchObject({ partial: true, search, parts: [{ kind: 'text' }] })
      })

      it('an answer item with a search gives an entry with it; one without gives null', () => {
        const items: TranscriptItem[] = [
          { kind: 'answer', seq: 1, runId: 'r1', time: 0, parts: [], search },
          { kind: 'answer', seq: 2, runId: 'r2', time: 0, parts: [] }
        ]
        const entries = runView({ ...emptyTranscript, items }).entries

        expect(entries).toMatchObject([
          { kind: 'answer', search },
          { kind: 'answer', search: null }
        ])
      })
    })

    it('message.completed adds one with text, and none with only reasoning', () => {
      const completed = (parts: object[]): Transcript =>
        apply(base(1), 'message.completed', 4, { chatId: 'c1', parts, stats, partial: false })

      expect(count(completed([{ kind: 'text', text: 'Hi' }]))).toBe(2)
      expect(count(completed([{ kind: 'reasoning', text: 'hmm' }]))).toBe(1)
    })

    it('a failed run.finished that marks a partial answer with text takes one off', () => {
      const partial = base(2, [
        started.items[0],
        { kind: 'answer', seq: 3, runId: 'r1', time: 0, parts: [{ kind: 'text', text: 'a' }], partial: true }
      ])

      const failed = apply(partial, 'run.finished', 4, {
        chatId: 'c1',
        state: 'failed',
        error: { code: 'backend_failed', message: 'It stopped.' }
      })

      expect(count(failed)).toBe(1)
    })

    it("turn.retracted removes its run's input and answer", () => {
      expect(count(apply(base(2), 'turn.retracted', 4, { runId: 'r1' }, 'chat:c1'))).toBe(0)
    })

    it('compaction.completed sets the count to the items kept', () => {
      const items = [
        ...started.items,
        { kind: 'input' as const, seq: 4, runId: 'r2', time: 0, text: 'B' },
        {
          kind: 'answer' as const,
          seq: 5,
          runId: 'r2',
          time: 0,
          parts: [{ kind: 'text' as const, text: 'b' }]
        }
      ]

      const compacted = apply(base(4, items), 'compaction.completed', 6, {
        chatId: 'c1',
        firstKeptSeq: 4,
        summary: 's',
        tokensBefore: 100,
        tokensAfter: 20
      })

      expect(count(compacted)).toBe(2)
    })

    it('never goes below 0', () => {
      expect(count(apply(base(0), 'turn.retracted', 4, { runId: 'r1' }, 'chat:c1'))).toBe(0)
    })
  })

  it('an ephemeral message.delta returns the very same object', () => {
    const delta: Event = { type: 'message.delta', stream: 'run:r1', v: 1, time: 0, data: { text: 'x', n: 1 } }

    expect(applyRunEvent(started, delta)).toBe(started)
  })
})

describe('event routing', () => {
  const event = (type: string, stream: string, data: object): Event =>
    ({ type, stream, seq: 1, v: 1, time: 0, data }) as Event

  it.each([
    [event('run.queued', 'run:r1', { chatId: 'c1' }), 'c1', 'r1'],
    [event('input.received', 'run:r1', { chatId: 'c1' }), 'c1', 'r1'],
    [event('message.completed', 'run:r1', { chatId: 'c1' }), 'c1', 'r1'],
    [event('compaction.completed', 'run:r1', { chatId: 'c1' }), 'c1', 'r1'],
    [event('compact.requested', 'run:r1', { chatId: 'c1' }), 'c1', 'r1'],
    [event('compaction.failed', 'run:r1', { chatId: 'c1' }), 'c1', 'r1'],
    [event('compaction.skipped', 'run:r1', { chatId: 'c1' }), 'c1', 'r1'],
    [event('message.delta', 'run:r1', { text: 'x', n: 1 }), null, 'r1'],
    [event('chat.model', 'chat:c2', { model: 'tiny' }), 'c2', null],
    [event('turn.retracted', 'chat:c2', { runId: 'r1' }), 'c2', null],
    [event('chat.deleted', 'system', { chatId: 'c3' }), 'c3', null],
    [event('model.state', 'system', { models: [] }), null, null]
  ])('%#: %o belongs to chat %s, run %s', (e, chat, runId) => {
    expect(chatIdOf(e)).toBe(chat)
    expect(runIdOf(e)).toBe(runId)
  })

  it('estimates tokens as core does', () => {
    expect(estimateTokens('abcdefg')).toBe(2)
  })
})

describe('answerState and waitingLine', () => {
  const live = (text: string, reasoning: string): LiveAnswer => ({ text, reasoning, n: 1, reasoningAt: null })
  const waiting: SchedState = {
    holder: 'r9',
    waiting: [{ runId: 'r1', why: 'another chat is answering' }]
  }

  it.each<
    [string, RunSnapshot | null, LiveAnswer | undefined, SchedState | null, boolean, string, string | null]
  >([
    ['no run', null, undefined, null, false, 'idle', null],
    ['interrupted', run({ state: 'interrupted' }), undefined, null, false, 'idle', null],
    [
      'queued, waiting for the lease',
      run({ state: 'queued' }),
      undefined,
      waiting,
      false,
      'thinking',
      'Waiting: another chat is answering'
    ],
    ['running, model loading', run(), undefined, null, true, 'thinking', 'Loading tiny…'],
    ['running, reasoning only', run(), live('', 'hmm'), null, true, 'thinking', null],
    ['running, text', run(), live('Hi', ''), null, false, 'streaming', null]
  ])('%s', (_name, activeRun, answer, sched, modelLoading, state, line) => {
    expect(answerState(activeRun, answer)).toBe(state)
    expect(waitingLine({ activeRun, live: answer, sched, model: 'tiny', modelLoading })).toBe(line)
  })

  it('a running run without a live entry is idle', () => {
    expect(answerState(run(), live('Hi', ''), false)).toBe('idle')
    expect(answerState(run(), undefined, false)).toBe('idle')
  })
})

describe('quotedInput', () => {
  it('writes each line as a blockquote, an empty line as >, then the text', () => {
    expect(quotedInput('Explain', [{ text: 'one\n\ntwo\r\nthree' }])).toBe(
      '> one\n>\n> two\n> three\n\nExplain'
    )
    expect(quotedInput('Explain', undefined)).toBe('Explain')
    expect(quotedInput('Explain', [])).toBe('Explain')
  })

  it('writes two quotes a blank line apart, then the text', () => {
    expect(quotedInput('Explain', [{ text: 'a\nb' }, { text: 'c' }])).toBe('> a\n> b\n\n> c\n\nExplain')
  })

  it('writes a reply under its quote, and no text when blank', () => {
    const quotes = [{ text: 'a', reply: 'r1' }, { text: 'b' }]
    expect(quotedInput('why?', quotes)).toBe('> a\n\nr1\n\n> b\n\nwhy?')
    expect(quotedInput('  ', quotes)).toBe('> a\n\nr1\n\n> b')
  })
})

describe('compact runs', () => {
  const queued = (action?: 'compact'): Event =>
    ({
      type: 'run.queued',
      stream: 'run:r1',
      seq: 1,
      v: 1,
      time: 0,
      data: { chatId: 'c1', model: 'tiny', origin: 'user', profile: 'chat', requestId: 'q', action }
    }) as Event
  const base = (): Transcript => ({ ...emptyTranscript })

  it('run.queued puts the action on the run; an ask run has none', () => {
    const compact = applyRunEvent(base(), queued('compact'))
    const ask = applyRunEvent(base(), { ...queued(), data: { ...queued().data, action: undefined } } as Event)

    expect(compact.activeRun?.action).toBe('compact')
    expect(compact.runs[0].action).toBe('compact')
    expect(ask.activeRun).not.toHaveProperty('action')
  })

  it('an input received while it compacts goes between "summarising" and the live answer', () => {
    const transcript: Transcript = {
      ...base(),
      seq: 2,
      items: [
        { kind: 'compact', seq: 1, runId: 'r1', time: 0, compactState: 'pending' },
        { kind: 'input', seq: 2, runId: 'r1', time: 0, text: 'more' }
      ],
      runs: [run({ action: 'compact' })],
      activeRun: run({ action: 'compact' })
    }

    expect(runView(transcript).entries.map((entry) => entry.kind)).toEqual(['summarising', 'input', 'live'])
  })

  it.each([
    ['compact', true],
    ['ask', false]
  ] as const)('a failed %s run has a notice with compact %s', (kind, compact) => {
    const failed = run({
      state: 'failed',
      error: { code: 'backend_failed', message: 'x' },
      ...(kind === 'compact' ? { action: 'compact' as const } : {})
    })
    const transcript: Transcript = {
      ...base(),
      items: [{ kind: 'input', seq: 1, runId: 'r1', time: 0, text: 'hi' }],
      runs: [failed]
    }

    expect(runView(transcript).entries.at(-1)).toMatchObject({ kind: 'notice', notice: 'failed', compact })
  })

  it('a compact-only run with no items shows nothing, failed or not', () => {
    const failed = run({
      id: 'r1',
      seq: 1,
      state: 'failed',
      action: 'compact',
      error: { code: 'backend_failed', message: 'x' }
    })
    const ask = run({ id: 'r2', seq: 2, state: 'done' })
    const transcript: Transcript = {
      ...base(),
      items: [
        { kind: 'input', seq: 3, runId: 'r2', time: 0, text: 'again' },
        { kind: 'answer', seq: 4, runId: 'r2', time: 0, parts: [{ kind: 'text', text: 'a' }] }
      ],
      runs: [failed, ask]
    }

    expect(shown(runView(transcript).entries)).toEqual(['input ag', 'answer a'])
  })

  const inputs = (n: number, from = 1): Transcript['items'] =>
    Array.from({ length: n }, (_, i) => ({
      kind: 'input' as const,
      seq: from + i,
      runId: 'r1',
      time: 0,
      text: 'q'
    }))
  const summary = (seq: number, firstKeptSeq: number): Transcript['items'][number] => ({
    kind: 'summary',
    seq,
    runId: 'r1',
    time: 0,
    text: 's',
    firstKeptSeq
  })

  it.each([
    ['three inputs', inputs(3), false],
    ['four inputs', inputs(4), true],
    ['a summary leaving three inputs', [...inputs(4), summary(5, 2)], false],
    ['a summary leaving four inputs', [...inputs(5), summary(6, 2)], true]
  ])('compactable: %s', (_name, items, expected) => {
    const view = runView({ ...base(), items, runs: [run({ state: 'done' })], activeRun: null })

    expect(compactable(view)).toBe(expected)
  })
})

describe('lastAnswerSeq', () => {
  const answerAt = (seq: number, extra: Partial<TranscriptItem> = {}): TranscriptItem => ({
    kind: 'answer',
    seq,
    runId: 'r1',
    time: 0,
    parts: [{ kind: 'text', text: 'a' }],
    ...extra
  })
  const inputAt = (seq: number): TranscriptItem => ({ kind: 'input', seq, runId: 'r1', time: 0, text: 'q' })
  const summaryAt = (seq: number): TranscriptItem => ({
    kind: 'summary',
    seq,
    runId: 'r1',
    time: 0,
    text: 's',
    firstKeptSeq: 1
  })

  it.each<[string, TranscriptItem[], number | null]>([
    ['no entries', [], null],
    ['two answers', [inputAt(1), answerAt(2), inputAt(3), answerAt(4)], 4],
    ['a failed last answer', [inputAt(1), answerAt(2), inputAt(3), answerAt(4, { failed: true })], 2],
    ['only failed answers', [inputAt(1), answerAt(2, { failed: true })], null],
    ['a partial answer', [inputAt(1), answerAt(2, { partial: true })], 2],
    ['a summary after the last answer', [inputAt(1), answerAt(2), summaryAt(3)], 2]
  ])('lastAnswerSeq: %s', (_name, items, expected) => {
    const view = runView({ ...emptyTranscript, items, runs: [run({ state: 'done' })], activeRun: null })

    expect(lastAnswerSeq(view)).toBe(expected)
  })
})

describe('compact requests in the transcript', () => {
  const input = (seq: number, text: string): TranscriptItem => ({
    kind: 'input',
    seq,
    runId: 'r1',
    time: 0,
    text
  })
  const answer = (seq: number, text: string): TranscriptItem => ({
    kind: 'answer',
    seq,
    runId: 'r1',
    time: 0,
    parts: [{ kind: 'text', text }]
  })
  const request = (
    seq: number,
    compactState: 'pending' | 'done' | 'failed' | 'skipped',
    error?: { code: string; message: string }
  ): TranscriptItem => ({
    kind: 'compact',
    seq,
    runId: 'r1',
    time: 0,
    compactState,
    ...(error ? { error } : {})
  })
  const view = (items: TranscriptItem[], runs: RunSnapshot[]): RunView =>
    runView({ ...emptyTranscript, items, runs, activeRun: null })
  const at = (seq: number, type: string, data: object): Event =>
    ({ type, stream: 'run:r1', seq, v: 1, time: 0, data }) as Event
  const run5 = (t: Transcript): string[] =>
    shown(runView(t).entries.filter((entry) => entry.runId === 'run5'))

  it('compact_queued: the request waits after the answered input, and q6 follows it', () => {
    const events = fixture('compact_queued')
    const requested = events.findIndex((e) => e.type === 'compact.requested')
    const q6 = events.findIndex((e) => e.type === 'input.received' && (e.seq ?? 0) > requested + 1)

    expect(run5(fold(events.slice(0, requested + 1)))).toEqual(['input q5', 'live', 'summarising'])
    expect(run5(fold(events.slice(0, q6 + 1)))).toEqual([
      'input q5',
      'live',
      'summarising',
      'input q6 (queued)'
    ])
  })

  it('compact_queued, folded fully: the summary lands after a5, with no summarising line and no focus', () => {
    const entries = runView(fold(fixture('compact_queued'))).entries.filter((e) => e.runId === 'run5')

    expect(shown(entries)).toEqual(['input q5', 'answer a5', 'summary', 'input q6', 'answer a6'])
    expect(entries[2]).toMatchObject({ kind: 'summary', focus: null })
  })

  it('compact_now, folded to run.started of run5, still ends with summarising', () => {
    const events = fixture('compact_now')
    const started = events.findIndex((e) => e.type === 'run.started' && e.stream === 'run:run5')

    expect(runView(fold(events.slice(0, started + 1))).entries.at(-1)).toMatchObject({ kind: 'summarising' })
  })

  it('an automatic summary inside a run of inputs q1, q2 sits after a1 and before q2', () => {
    const summary: TranscriptItem = { kind: 'summary', seq: 3, runId: 'r1', time: 0, text: 's' }
    const items = [input(1, 'q1'), answer(2, 'a1'), summary, input(4, 'q2'), answer(5, 'a2')]

    expect(shown(view(items, [run({ state: 'done' })]).entries)).toEqual([
      'input q1',
      'answer a1',
      'summary',
      'input q2',
      'answer a2'
    ])
  })

  it('a failed request with an input behind it shows one failed notice between the pairs', () => {
    const failure = { code: 'summary_failed', message: "The earlier messages couldn't be summarised." }
    const items = [
      input(1, 'q1'),
      answer(2, 'a1'),
      request(3, 'failed', failure),
      input(4, 'q2'),
      answer(5, 'a2')
    ]
    const entries = view(items, [run({ state: 'done' })]).entries

    expect(shown(entries)).toEqual([
      'input q1',
      'answer a1',
      'failed summary_failed',
      'input q2',
      'answer a2'
    ])
    expect(entries[2]).toMatchObject({ notice: 'failed', compact: true })
  })

  it('a run that finished failed on its last request shows exactly one failed notice', () => {
    const failure = { code: 'summary_failed', message: 'x' }
    const items = [input(1, 'q1'), answer(2, 'a1'), request(3, 'failed', failure)]
    const failed = run({ state: 'failed', error: failure })

    expect(shown(view(items, [failed]).entries)).toEqual(['input q1', 'answer a1', 'failed summary_failed'])
  })

  it('a pending request in a run that is stopped shows no summarising line afterwards', () => {
    const queued = at(1, 'run.queued', {
      chatId: 'c1',
      model: 'tiny',
      origin: 'user',
      profile: 'chat',
      requestId: 'q'
    })
    const folded = fold([
      queued,
      at(2, 'input.received', { chatId: 'c1', requestId: 'q', text: 'hi' }),
      at(3, 'compact.requested', { chatId: 'c1' })
    ])
    expect(runView(folded).entries.some((e) => e.kind === 'summarising')).toBe(true)

    const stopped = applyRunEvent(folded, at(4, 'run.finished', { chatId: 'c1', state: 'stopped' }))

    expect(runView(stopped).entries.some((e) => e.kind === 'summarising')).toBe(false)
  })

  it('a compaction.completed without requestSeq leaves a pending request pending', () => {
    const folded = fold([
      at(1, 'compact.requested', { chatId: 'c1' }),
      at(2, 'compaction.completed', {
        chatId: 'c1',
        firstKeptSeq: 1,
        summary: 's',
        tokensBefore: 10,
        tokensAfter: 5
      })
    ])

    expect(folded.items[0]).toMatchObject({ kind: 'compact', compactState: 'pending' })
  })

  it('a request settles by its requestSeq: done with the focus on the summary, failed with its error', () => {
    const error = { code: 'summary_failed', message: 'x' }
    const done = fold([
      at(1, 'compact.requested', { chatId: 'c1', focus: 'dates' }),
      at(2, 'compaction.completed', {
        chatId: 'c1',
        firstKeptSeq: 1,
        requestSeq: 1,
        focus: 'dates',
        summary: 's',
        tokensBefore: 10,
        tokensAfter: 5
      })
    ])
    const failed = fold([
      at(1, 'compact.requested', { chatId: 'c1' }),
      at(2, 'compaction.failed', { chatId: 'c1', requestSeq: 1, error })
    ])

    expect(done.items).toMatchObject([
      { kind: 'compact', compactState: 'done', text: 'dates' },
      { kind: 'summary', focus: 'dates' }
    ])
    expect(failed.items[0]).toMatchObject({ compactState: 'failed', error })
  })
})
