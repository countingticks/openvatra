import { afterEach, describe, expect, it, vi } from 'vitest'
import { createApp } from '@app/createApp'
import { coreApi } from '@app/core/coreApi'
import type { ChatBody, Event, SchedState, Transcript } from '@app/core/generated'
import { runView, selectSched } from '@app/features/runs'
import type { AppStore } from '@app/store/store'
import { fakePlatform } from '../../../fakePlatform'
import { createFakeCoreHttp, type FakeCoreHttp } from '../../../fakeCoreHttp'

const transcriptPath = '/api/chats/c1/messages'

const snapshot = (seq: number): Transcript => ({
  seq,
  items: [],
  runs: [],
  activeRun: null,
  context: { used: 0, size: 0, parts: { system: 0, messages: 0, messageCount: 0, search: 0, files: 0 } }
})

const event = (type: string, seq: number, data: object, stream = 'run:r1'): Event =>
  ({ type, stream, seq, v: 1, time: 0, data }) as Event

const input = (seq: number, text: string): Event =>
  event('input.received', seq, { chatId: 'c1', requestId: `req-${seq}`, text })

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

interface Connected {
  store: AppStore
  http: FakeCoreHttp
  push(...events: Event[]): void
  /** Pushes a sched.state marker after what came before and waits for it: everything before it has been applied. */
  flush(): Promise<void>
  /** Holds GET /messages until release() is called. */
  gate: { release(): void }
}

let marker = 0

async function connect(options: { gated?: boolean } = {}): Promise<Connected> {
  const http = createFakeCoreHttp()
  let release = (): void => {}
  const opened = new Promise<void>((resolve) => {
    release = resolve
  })
  const fetch: typeof globalThis.fetch = async (request, init) => {
    const url = request instanceof Request ? request.url : String(request)
    if (options.gated && url.endsWith(transcriptPath)) await opened
    return http.fetch(request, init)
  }
  vi.stubGlobal('fetch', fetch)
  const fake = fakePlatform({
    coreState: {
      status: 'ready',
      port: 53121,
      version: '1.0.0',
      connection: { baseUrl: 'http://127.0.0.1:53121', token: 'a'.repeat(64) }
    }
  })
  const store = createApp({ platform: fake.platform })
  await vi.waitFor(() => expect(http.openStreams()).toBe(1))
  const push = (...events: Event[]): void => events.forEach((data) => http.push({ data }))
  const flush = async (): Promise<void> => {
    const sched: SchedState = { holder: `marker-${++marker}`, waiting: [] }
    push({ type: 'sched.state', stream: 'system', v: 1, time: 0, data: sched } as Event)
    await vi.waitFor(() => expect(selectSched(store.getState())).toEqual(sched))
  }
  return { store, http, push, flush, gate: { release } }
}

const cachedTranscript = (store: AppStore): Transcript | undefined =>
  coreApi.endpoints.getTranscript.select({ id: 'c1' })(store.getState()).data

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('registerRuns', () => {
  it('applies input.received and message.completed to a cached transcript', async () => {
    const { store, http, push, flush } = await connect()
    http.answer(transcriptPath, snapshot(3))
    await store.dispatch(coreApi.endpoints.getTranscript.initiate({ id: 'c1' }))

    push(
      input(4, 'hi'),
      event('message.completed', 5, {
        chatId: 'c1',
        model: 'tiny',
        partial: false,
        parts: [{ kind: 'text', text: 'Hello' }],
        stats
      })
    )
    await flush()

    expect(runView(cachedTranscript(store)!).entries).toMatchObject([
      { kind: 'input', text: 'hi' },
      { kind: 'answer', parts: [{ kind: 'text', text: 'Hello' }] }
    ])
  })

  it("puts an answer's links in the cached transcript without reading it again", async () => {
    const { store, http, push, flush } = await connect()
    http.answer(transcriptPath, {
      ...snapshot(5),
      items: [{ kind: 'answer', seq: 5, runId: 'r1', time: 0, parts: [{ kind: 'text', text: 'Hello' }] }]
    })
    await store.dispatch(coreApi.endpoints.getTranscript.initiate({ id: 'c1' }))
    const reads = (): number => http.requests.filter(({ url }) => url.endsWith(transcriptPath)).length
    const before = reads()
    const links = [{ from: 0, to: 5, attachmentId: 'a1', text: 'Hello' }]

    push(event('answer.linked', 6, { chatId: 'c1', seq: 5, links }))
    await flush()

    expect(cachedTranscript(store)).toMatchObject({ seq: 6, items: [{ kind: 'answer', links }] })
    expect(before).toBe(1)
    expect(reads()).toBe(1)
  })

  it('ignores an event at or below the snapshot seq', async () => {
    const { store, http, push, flush } = await connect()
    http.answer(transcriptPath, snapshot(7))
    await store.dispatch(coreApi.endpoints.getTranscript.initiate({ id: 'c1' }))
    const before = cachedTranscript(store)

    push(input(6, 'old'), input(7, 'same'))
    await flush()

    expect(cachedTranscript(store)).toBe(before)
  })

  it('applies the events that arrived while the transcript loaded, except those it already holds', async () => {
    const { store, http, push, flush, gate } = await connect({ gated: true })
    http.answer(transcriptPath, snapshot(7))
    const loading = store.dispatch(coreApi.endpoints.getTranscript.initiate({ id: 'c1' }))

    push(input(6, 'old'), input(8, 'new'))
    await flush()
    gate.release()
    await loading

    await vi.waitFor(() => expect(cachedTranscript(store)?.seq).toBe(8))
    expect(cachedTranscript(store)?.items.map((item) => item.text)).toEqual(['new'])
  })

  it('drops an event for a chat with no cached transcript, without asking core', async () => {
    const { store, http, push, flush } = await connect()

    push(input(4, 'hi'))
    await flush()

    expect(cachedTranscript(store)).toBeUndefined()
    expect(http.requests.some((request) => request.url.includes('/api/chats/c1'))).toBe(false)
  })

  const contextEvent = (used: number, chatId = 'c1'): Event =>
    ({
      type: 'chat.context',
      stream: `chat:${chatId}`,
      v: 1,
      time: 0,
      data: {
        chatId,
        used,
        size: 4096,
        parts: { system: 1, messages: used - 1, messageCount: 2, search: 0, files: 0 }
      }
    }) as Event

  it('replaces the cached context with the numbers of a chat.context', async () => {
    const { store, http, push, flush } = await connect()
    http.answer(transcriptPath, snapshot(1))
    await store.dispatch(coreApi.endpoints.getTranscript.initiate({ id: 'c1' }))

    push(contextEvent(500))
    await flush()

    expect(cachedTranscript(store)?.context).toEqual({
      used: 500,
      size: 4096,
      parts: { system: 1, messages: 499, messageCount: 2, search: 0, files: 0 }
    })
  })

  it('keeps the newest chat.context that arrived while the transcript loaded, after the held events', async () => {
    const { store, http, push, flush, gate } = await connect({ gated: true })
    http.answer(transcriptPath, snapshot(7))
    const loading = store.dispatch(coreApi.endpoints.getTranscript.initiate({ id: 'c1' }))

    push(contextEvent(100), input(8, 'new'), contextEvent(200))
    await flush()
    gate.release()
    await loading

    await vi.waitFor(() => expect(cachedTranscript(store)?.seq).toBe(8))
    expect(cachedTranscript(store)?.items.map((item) => item.text)).toEqual(['new'])
    expect(cachedTranscript(store)?.context.used).toBe(200)
  })

  it('ignores a chat.context for a chat with no cached transcript, without asking core', async () => {
    const { store, http, push, flush } = await connect()

    push(contextEvent(500))
    await flush()

    expect(cachedTranscript(store)).toBeUndefined()
    expect(http.requests.some((request) => request.url.includes('/api/chats/c1'))).toBe(false)
  })

  it("leaves another chat's cached context as it was", async () => {
    const { store, http, push, flush } = await connect()
    http.answer(transcriptPath, snapshot(1))
    await store.dispatch(coreApi.endpoints.getTranscript.initiate({ id: 'c1' }))
    const before = cachedTranscript(store)?.context

    push(contextEvent(500, 'c2'))
    await flush()

    expect(cachedTranscript(store)?.context).toBe(before)
  })

  it('patches a cached getChat with chat.model, run.queued and run.finished', async () => {
    const { store, http, push, flush } = await connect()
    const body: ChatBody = {
      seq: 2,
      chat: { id: 'c1', model: 'tiny', title: 'Hello', titleSource: 'auto', updatedAt: 0, activeRun: null }
    }
    http.answer('/api/chats/c1', body)
    await store.dispatch(coreApi.endpoints.getChat.initiate({ id: 'c1' }))
    const chat = (): ChatBody | undefined =>
      coreApi.endpoints.getChat.select({ id: 'c1' })(store.getState()).data

    push(
      event('chat.model', 3, { model: 'big' }, 'chat:c1'),
      event('run.queued', 4, { chatId: 'c1', model: 'big', origin: 'user', profile: 'chat', requestId: 'q' })
    )
    await flush()
    expect(chat()).toMatchObject({ seq: 4, chat: { model: 'big', activeRun: { id: 'r1', state: 'queued' } } })

    push(event('run.finished', 5, { chatId: 'c1', state: 'done' }))
    await flush()
    expect(chat()).toMatchObject({ seq: 5, chat: { activeRun: null } })
  })

  it('patches a cached getChat with chat.options and moves its seq', async () => {
    const { store, http, push, flush } = await connect()
    http.answer('/api/chats/c1', {
      seq: 2,
      chat: { id: 'c1', model: 'tiny', title: 'Hello', titleSource: 'auto', updatedAt: 0, activeRun: null }
    } satisfies ChatBody)
    await store.dispatch(coreApi.endpoints.getChat.initiate({ id: 'c1' }))

    const options = { thinking: false, effort: 'high', preset: 'precise', instructions: 'Be brief' }
    push(event('chat.options', 3, options, 'chat:c1'))
    await flush()

    expect(coreApi.endpoints.getChat.select({ id: 'c1' })(store.getState()).data).toMatchObject({
      seq: 3,
      chat: { options }
    })
  })

  it('patches a cached getChat with chat.titled, but never an auto title over a user one', async () => {
    const { store, http, push, flush } = await connect()
    const body: ChatBody = {
      seq: 2,
      chat: { id: 'c1', model: 'tiny', title: 'Hello', titleSource: 'auto', updatedAt: 0, activeRun: null }
    }
    http.answer('/api/chats/c1', body)
    await store.dispatch(coreApi.endpoints.getChat.initiate({ id: 'c1' }))
    const chat = (): ChatBody | undefined =>
      coreApi.endpoints.getChat.select({ id: 'c1' })(store.getState()).data

    push(event('chat.titled', 3, { title: 'Trip to Cluj', source: 'user' }, 'chat:c1'))
    await flush()
    expect(chat()).toMatchObject({ seq: 3, chat: { title: 'Trip to Cluj', titleSource: 'user' } })

    push(event('chat.titled', 4, { title: 'Cluj trip plans', source: 'auto' }, 'chat:c1'))
    await flush()
    expect(chat()).toMatchObject({ chat: { title: 'Trip to Cluj', titleSource: 'user' } })
  })

  it('patches a cached getChat with chat.archived and chat.pinned, never both', async () => {
    const { store, http, push, flush } = await connect()
    http.answer('/api/chats/c1', {
      seq: 2,
      chat: { id: 'c1', model: 'tiny', title: 'Hello', titleSource: 'auto', updatedAt: 0, activeRun: null }
    } satisfies ChatBody)
    await store.dispatch(coreApi.endpoints.getChat.initiate({ id: 'c1' }))
    const chat = (): ChatBody['chat'] | undefined =>
      coreApi.endpoints.getChat.select({ id: 'c1' })(store.getState()).data?.chat
    const filed = (type: string, seq: number, data: object): Event =>
      ({ type, stream: 'chat:c1', seq, v: 1, time: seq * 10, data }) as Event

    push(filed('chat.archived', 3, { archived: true }))
    await flush()
    expect(chat()).toMatchObject({ archivedAt: 30, updatedAt: 0 })

    push(filed('chat.archived', 4, { archived: false }))
    await flush()
    expect(chat()).not.toHaveProperty('archivedAt')

    push(filed('chat.archived', 5, { archived: true }), filed('chat.pinned', 6, { pinned: true }))
    await flush()
    expect(chat()).toMatchObject({ pinnedAt: 60 })
    expect(chat()).not.toHaveProperty('archivedAt')
  })

  it('patches a cached getChat with chat.project, in and out', async () => {
    const { store, http, push, flush } = await connect()
    http.answer('/api/chats/c1', {
      seq: 2,
      chat: {
        id: 'c1',
        model: 'tiny',
        title: 'Hello',
        titleSource: 'auto',
        updatedAt: 0,
        pinnedAt: 5,
        activeRun: null
      }
    } satisfies ChatBody)
    await store.dispatch(coreApi.endpoints.getChat.initiate({ id: 'c1' }))
    const chat = (): ChatBody['chat'] | undefined =>
      coreApi.endpoints.getChat.select({ id: 'c1' })(store.getState()).data?.chat

    push(event('chat.project', 3, { projectId: 'p1' }, 'chat:c1'))
    await flush()
    expect(chat()).toMatchObject({ projectId: 'p1', pinnedAt: 5, updatedAt: 0 })

    push(event('chat.project', 4, { projectId: '' }, 'chat:c1'))
    await flush()
    expect(chat()).not.toHaveProperty('projectId')
    expect(chat()).toMatchObject({ pinnedAt: 5, updatedAt: 0 })
  })
})
