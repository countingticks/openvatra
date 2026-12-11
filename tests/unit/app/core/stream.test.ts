import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { coreApi } from '@app/core/coreApi'
import type { Event, Model } from '@app/core/generated'
import { coreEvent, liveDeltas, type DeltaEvent } from '@app/core/events'
import { followCoreState } from '@app/core/followCoreState'
import { followCoreStream } from '@app/core/stream'
import { createApp } from '@app/createApp'
import { createAppStore, type AppStore } from '@app/store/store'
import type { CoreConnection, CoreState } from '@shared/core'
import { fakePlatform } from '../../fakePlatform'
import { createFakeCoreHttp, type FakeCoreHttp } from '../../fakeCoreHttp'

const first: CoreConnection = { baseUrl: 'http://127.0.0.1:53121', token: 'a'.repeat(64) }
const second: CoreConnection = { baseUrl: 'http://127.0.0.1:53999', token: 'b'.repeat(64) }
const ready = (to: CoreConnection): CoreState => ({
  status: 'ready',
  port: Number(new URL(to.baseUrl).port),
  version: '1.0.0',
  connection: to
})

const model: Model = {
  id: 'qwen3-8b',
  state: 'ready',
  busy: false,
  kind: 'chat',
  sizeBytes: 5_000_000_000,
  context: null,
  moe: false,
  name: 'qwen3-8b',
  quant: null,
  tags: [],
  memory: null
}

const modelState: Event = {
  time: 1,
  stream: 'system',
  type: 'model.state',
  v: 1,
  data: { models: [model] }
}

interface Harness {
  store: AppStore
  http: FakeCoreHttp
  /** Plays main's core:state push. */
  push(state: CoreState): void
  /** The /api/events requests so far. */
  streamRequests(): { url: string; authorization: string | null }[]
}

let harness: Harness | undefined

function setup(): Harness {
  const http = createFakeCoreHttp()
  vi.stubGlobal('fetch', http.fetch)
  const fake = fakePlatform()
  const store = createApp({ platform: fake.platform })
  harness = {
    store,
    http,
    push: fake.core.emit,
    streamRequests: () => http.requests.filter((request) => new URL(request.url).pathname === '/api/events')
  }
  return harness
}

/** Lets pending promises and stream reads run, without moving the clock, until the condition holds. */
async function until(condition: () => boolean): Promise<void> {
  for (let turn = 0; turn < 100; turn++) {
    if (condition()) return
    await vi.advanceTimersByTimeAsync(0)
  }
  throw new Error('condition not met after 100 turns')
}

/** Lets everything pending settle without moving the clock. */
async function settle(): Promise<void> {
  for (let turn = 0; turn < 20; turn++) await vi.advanceTimersByTimeAsync(0)
}

const cachedModels = (store: AppStore): unknown =>
  coreApi.endpoints.listModels.select()(store.getState()).data

beforeEach(() => {
  vi.useFakeTimers()
})

afterEach(() => {
  // The stream lives as long as its store; closing it keeps a test's stream from outliving the test.
  harness?.push({ status: 'starting' })
  harness = undefined
  vi.useRealTimers()
  vi.restoreAllMocks()
})

describe('followCoreStream', () => {
  it('opens one stream on a ready state, with the bearer header and no query the first time', async () => {
    const { http, push, streamRequests } = setup()

    push(ready(first))
    await until(() => http.openStreams() === 1)

    expect(streamRequests()).toEqual([
      expect.objectContaining({
        url: 'http://127.0.0.1:53121/api/events',
        authorization: `Bearer ${first.token}`
      })
    ])
    expect(streamRequests().every((request) => !new URL(request.url).searchParams.has('stream'))).toBe(true)
  })

  it("sends a durable event's seq and the hello's log as after and log on the next connection", async () => {
    const { http, push, streamRequests } = setup()
    push(ready(first))
    await until(() => http.openStreams() === 1)

    http.push({
      data: {
        seq: 7,
        time: 1,
        stream: 'system',
        type: 'config.changed',
        v: 1,
        data: { section: 'models', rev: 2 }
      }
    })
    await settle()
    http.endStreams()
    await settle()
    await vi.advanceTimersByTimeAsync(500)
    await until(() => streamRequests().length === 2)

    expect(streamRequests()[1].url).toBe('http://127.0.0.1:53121/api/events?after=7&log=log-1')
  })

  it('reconnects 0.5 s after core ends the stream, then 1 s later if that fails, with the bookmark', async () => {
    const { http, push, streamRequests } = setup()
    push(ready(first))
    await until(() => http.openStreams() === 1)
    http.answer('/api/events', { error: 'unavailable', message: 'core is stopping' }, { status: 503 })

    http.endStreams()
    await settle()
    await vi.advanceTimersByTimeAsync(499)
    await settle()
    expect(streamRequests()).toHaveLength(1)
    await vi.advanceTimersByTimeAsync(1)
    await until(() => streamRequests().length === 2)

    await settle()
    await vi.advanceTimersByTimeAsync(999)
    await settle()
    expect(streamRequests()).toHaveLength(2)
    await vi.advanceTimersByTimeAsync(1)
    await until(() => streamRequests().length === 3)

    const bookmarked = 'http://127.0.0.1:53121/api/events?after=0&log=log-1'
    expect(
      streamRequests()
        .map((request) => request.url)
        .slice(1)
    ).toEqual([bookmarked, bookmarked])
  })

  it('aborts the old stream and opens one on the new base URL when the connection changes', async () => {
    const { http, push, streamRequests } = setup()
    push(ready(first))
    await until(() => http.openStreams() === 1)
    await settle() // the hello is read, so there is a bookmark to send

    push(ready(second))
    await until(() => streamRequests().length === 2)
    await settle()

    expect(http.openStreams()).toBe(1)
    expect(streamRequests()[1]).toEqual(
      expect.objectContaining({
        url: 'http://127.0.0.1:53999/api/events?after=0&log=log-1',
        authorization: `Bearer ${second.token}`
      })
    )
  })

  it('closes the stream on a starting state and opens nothing until the next ready', async () => {
    const { http, push, streamRequests } = setup()
    push(ready(first))
    await until(() => http.openStreams() === 1)

    push({ status: 'starting' })
    await until(() => http.openStreams() === 0)
    await vi.advanceTimersByTimeAsync(10_000)
    expect(streamRequests()).toHaveLength(1)

    push(ready(first))
    await until(() => http.openStreams() === 1)
    expect(streamRequests()).toHaveLength(2)
  })

  it('skips a malformed frame and still applies the next one', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const { store, http, push } = setup()
    push(ready(first))
    await until(() => http.openStreams() === 1)

    http.push({ data: 'not an event' })
    http.push({ data: modelState })

    await until(() => cachedModels(store) !== undefined)
    expect(cachedModels(store)).toEqual({ models: [model] })
    expect(warn).toHaveBeenCalledOnce()
  })

  it('fetches a query again once the connection arrives, when it failed before', async () => {
    const { store, http, push } = setup()
    http.answer('/api/version', { api: 1, version: '1.0.0' })
    const query = store.dispatch(coreApi.endpoints.getVersion.initiate())
    expect((await query).error).toEqual({ status: 'CORE_UNAVAILABLE' })

    push(ready(first))

    const version = (): unknown => coreApi.endpoints.getVersion.select()(store.getState()).data
    await until(() => version() !== undefined)
    expect(version()).toEqual({ api: 1, version: '1.0.0' })
    query.unsubscribe()
  })

  it('dispatches each event frame as one coreEvent action, in order', async () => {
    const http = createFakeCoreHttp()
    vi.stubGlobal('fetch', http.fetch)
    const fake = fakePlatform()
    const { store, startListening } = createAppStore({ platform: fake.platform })
    const seen: Event[] = []
    startListening({ actionCreator: coreEvent, effect: (action) => void seen.push(action.payload) })
    const stop = followCoreStream({
      dispatch: store.dispatch,
      getState: store.getState,
      subscribe: store.subscribe
    })
    followCoreState(fake.platform.core, store.dispatch)
    const durable = (seq: number): Event => ({
      seq,
      time: 1,
      stream: 'system',
      type: 'config.changed',
      v: 1,
      data: { section: 'models', rev: seq }
    })
    fake.core.emit(ready(first))
    await until(() => http.openStreams() === 1)

    http.push({ data: durable(1) })
    http.push({ data: durable(2) })

    // The fake core also sends its retained events when the stream opens; only the two durable ones matter here.
    const changes = (): Event[] => seen.filter((event) => event.type === 'config.changed')
    await until(() => changes().length === 2)
    expect(changes()).toEqual([durable(1), durable(2)])
    stop()
  })

  describe('answer deltas', () => {
    const delta = (n: number, stream = 'run:r1'): Event =>
      ({ stream, type: 'message.delta', v: 1, time: 1, data: { text: `t${n}`, n } }) as Event
    const durable: Event = {
      seq: 9,
      time: 1,
      stream: 'run:r1',
      type: 'config.changed',
      v: 1,
      data: { section: 'models', rev: 9 }
    }

    /** Opens a stream and records the batches and the other events as { kind, ... } in dispatch order. */
    async function open(): Promise<{
      http: FakeCoreHttp
      seen: unknown[]
      stop: () => void
    }> {
      const http = createFakeCoreHttp()
      vi.stubGlobal('fetch', http.fetch)
      const fake = fakePlatform()
      const { store, startListening } = createAppStore({ platform: fake.platform })
      const seen: unknown[] = []
      startListening({
        actionCreator: liveDeltas,
        effect: (action) => void seen.push(action.payload.map((e: DeltaEvent) => e.data.n))
      })
      startListening({
        actionCreator: coreEvent,
        effect: (action) => {
          if (action.payload.type === 'config.changed') seen.push('durable')
          else if (action.payload.type.endsWith('.delta')) seen.push('LEAK')
        }
      })
      const stop = followCoreStream({
        dispatch: store.dispatch,
        getState: store.getState,
        subscribe: store.subscribe
      })
      followCoreState(fake.platform.core, store.dispatch)
      fake.core.emit(ready(first))
      await until(() => http.openStreams() === 1)
      return { http, seen, stop }
    }

    it('sends the deltas of one chunk as one liveDeltas, in order, and none as a coreEvent', async () => {
      const { http, seen, stop } = await open()

      http.pushChunk([1, 2, 3].map((n) => ({ data: delta(n) })))

      await until(() => seen.length === 1)
      await settle()
      expect(seen).toEqual([[1, 2, 3]])
      stop()
    })

    it('flushes the batch before another type and keeps the order across types', async () => {
      const { http, seen, stop } = await open()

      http.pushChunk([{ data: delta(1) }, { data: durable }, { data: delta(2) }])

      await until(() => seen.length === 3)
      expect(seen).toEqual([[1], 'durable', [2]])
      stop()
    })

    it('sends the deltas of two runs in one chunk as one liveDeltas', async () => {
      const { http, seen, stop } = await open()

      http.pushChunk([
        { data: delta(1, 'run:r1') },
        { data: delta(1, 'run:r2') },
        { data: delta(2, 'run:r1') }
      ])

      await until(() => seen.length === 1)
      await settle()
      expect(seen).toEqual([[1, 1, 2]])
      stop()
    })

    it('sends one liveDeltas per chunk when each delta arrives in its own chunk', async () => {
      const { http, seen, stop } = await open()

      http.push({ data: delta(1) })
      http.push({ data: delta(2) })

      await until(() => seen.length === 2)
      expect(seen).toEqual([[1], [2]])
      stop()
    })
  })
})
