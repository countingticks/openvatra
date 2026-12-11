import { describe, expect, it, vi } from 'vitest'
import { coreEvent, isDeltaEvent, liveDeltas, type DeltaEvent } from '@app/core/events'
import type { Event } from '@app/core/generated'
import { liveSlice, type LiveState } from '@app/features/runs/liveSlice'

const event = (type: string, data: object, stream = 'run:r1'): Event =>
  ({ type, stream, v: 1, time: 0, data }) as Event

const delta = (text: string, n: number, stream = 'run:r1'): Event =>
  event('message.delta', { text, n }, stream)

const fold = (events: Event[]): LiveState =>
  events.reduce(
    (state, e) => liveSlice.reducer(state, isDeltaEvent(e) ? liveDeltas([e]) : coreEvent(e)),
    liveSlice.getInitialState()
  )

describe('liveSlice', () => {
  it('appends deltas in order and drops one whose n it already has', () => {
    const state = fold([delta('Hel', 1), delta('lo', 2), delta('lo', 2)])

    expect(state.runs.r1).toMatchObject({ text: 'Hello', n: 2 })
  })

  it('a batch skips a delta the entry already holds and applies the rest', () => {
    const state = [
      coreEvent(event('message.partial', { text: 'ab', reasoning: '', n: 2 })),
      liveDeltas([delta('b', 2), delta('c', 3)] as DeltaEvent[])
    ].reduce((s, a) => liveSlice.reducer(s, a), liveSlice.getInitialState())

    expect(state.runs.r1).toMatchObject({ text: 'abc', n: 3 })
  })

  it('a batch with a reasoning delta then a message delta sets reasoning, its time and text', () => {
    const reasoning = event('reasoning.delta', { text: 'hmm', n: 1 })
    const state = liveSlice.reducer(
      liveSlice.getInitialState(),
      liveDeltas([reasoning, delta('hi', 2)] as DeltaEvent[])
    )

    expect(state.runs.r1).toMatchObject({ reasoning: 'hmm', text: 'hi', n: 2 })
    expect(state.runs.r1?.reasoningAt).not.toBeNull()
  })

  it('a partial replaces the entry; a later delta with its n is dropped, the next one appends', () => {
    const state = fold([
      delta('He', 1),
      event('message.partial', { text: 'Hello', reasoning: 'hmm', n: 5 }),
      delta('o', 5),
      delta('!', 6)
    ])

    expect(state.runs.r1).toMatchObject({ text: 'Hello!', reasoning: 'hmm', n: 6 })
  })

  it("prompt.progress sets the entry's progress and keeps its first time", () => {
    const progress = (processed: number): Event =>
      event('prompt.progress', { chatId: 'c1', processed, total: 2000 })
    let state = liveSlice.getInitialState()
    vi.useFakeTimers({ toFake: ['Date'] })
    try {
      vi.setSystemTime(1000)
      state = liveSlice.reducer(state, coreEvent(progress(100)))
      vi.setSystemTime(2500)
      state = liveSlice.reducer(state, coreEvent(progress(900)))
    } finally {
      vi.useRealTimers()
    }

    expect(state.runs.r1).toMatchObject({ n: 0, progress: { processed: 900, total: 2000, since: 1000 } })
  })

  it('search.progress sets the stage and pages; search.completed replaces it with the outcome', () => {
    const progress = (stage: string, pages?: number): Event =>
      event('search.progress', { chatId: 'c1', stage, ...(pages ? { pages } : {}) })
    expect(fold([progress('queries')]).runs.r1.search).toEqual({ stage: 'queries', pages: 0 })
    expect(fold([progress('queries'), progress('reading', 3)]).runs.r1.search).toEqual({
      stage: 'reading',
      pages: 3
    })

    const sources = [{ n: 1, title: 'A', url: 'https://a.org', snippet: '', fetched: true }]
    const done = fold([
      progress('reading', 3),
      event('search.completed', { chatId: 'c1', inputSeq: 1, queries: ['q'], sources })
    ])

    expect(done.runs.r1.search).toBeUndefined()
    expect(done.runs.r1.searched).toEqual({ queries: ['q'], sources })
  })

  it('a skipped search.completed clears the progress and leaves no outcome', () => {
    const state = fold([
      event('search.progress', { chatId: 'c1', stage: 'queries' }),
      event('search.completed', { chatId: 'c1', inputSeq: 1, queries: [], sources: [], skipped: true })
    ])

    expect(state.runs.r1.search).toBeUndefined()
    expect(state.runs.r1.searched).toBeUndefined()
  })

  it('a skipped search.completed for a run with no entry creates none', () => {
    const state = fold([
      event('search.completed', { chatId: 'c1', inputSeq: 1, queries: [], sources: [], skipped: true })
    ])

    expect(state.runs.r1).toBeUndefined()
  })

  it('search.failed stores the reason with no sources', () => {
    const state = fold([
      event('search.progress', { chatId: 'c1', stage: 'searching' }),
      event('search.failed', { chatId: 'c1', inputSeq: 1, reason: 'Nope.' })
    ])

    expect(state.runs.r1.search).toBeUndefined()
    expect(state.runs.r1.searched).toEqual({ queries: [], sources: [], failed: 'Nope.' })
  })

  it('a message.partial after search.completed keeps searched', () => {
    const state = fold([
      event('search.completed', { chatId: 'c1', inputSeq: 1, queries: ['q'], sources: [] }),
      event('message.partial', { text: 'Hi', reasoning: '', n: 2 })
    ])

    expect(state.runs.r1).toMatchObject({ text: 'Hi', searched: { queries: ['q'] } })
  })

  it('a delta after progress still appends at n 1', () => {
    const state = fold([
      event('prompt.progress', { chatId: 'c1', processed: 1, total: 2000 }),
      delta('Hi', 1)
    ])

    expect(state.runs.r1).toMatchObject({ text: 'Hi', n: 1 })
  })

  it('a partial drops the progress', () => {
    const state = fold([
      event('prompt.progress', { chatId: 'c1', processed: 1, total: 2000 }),
      event('message.partial', { text: 'Hello', reasoning: '', n: 1 })
    ])

    expect(state.runs.r1.progress).toBeUndefined()
  })

  it('ignores a partial older than the entry', () => {
    const state = fold([delta('abc', 3), event('message.partial', { text: 'a', reasoning: '', n: 1 })])

    expect(state.runs.r1).toMatchObject({ text: 'abc', n: 3 })
  })

  it('drops the entry on message.completed and run.finished, and keeps runs apart', () => {
    const state = fold([delta('one', 1), delta('two', 1, 'run:r2'), delta('three', 1, 'run:r3')])
    expect(state.runs.r2.text).toBe('two')

    const done = [
      event('message.completed', { chatId: 'c1', parts: [], partial: false, model: 'm', stats: {} }),
      event('run.finished', { chatId: 'c1', state: 'done' }, 'run:r2')
    ].reduce((s, e) => liveSlice.reducer(s, coreEvent(e)), state)

    expect(Object.keys(done.runs)).toEqual(['r3'])
    expect(done.runs.r3.text).toBe('three')
  })

  it('stores sched.state and replaces it', () => {
    const first = { holder: 'r1', waiting: [{ runId: 'r2', why: 'another chat is answering' }] }
    const second = { holder: 'r2', waiting: [] }

    expect(fold([event('sched.state', first, 'system')]).sched).toEqual(first)
    expect(
      fold([event('sched.state', first, 'system'), event('sched.state', second, 'system')]).sched
    ).toEqual(second)
  })
})
