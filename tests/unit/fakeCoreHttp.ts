// Plays core's HTTP side for the window's data layer: JSON answers per path, the write routes the window calls,
// the two model config sections with their revs, and /api/events streams the test pushes frames into. Stubbed in as fetch,
// so the real base query and event stream run against it.

import { defaultEngineSettings, defaultLlamacppSettings } from '@app/features/models/modelSettings'
import type { Choice, LocalApiStatus, SearchSettings } from '@app/core/generated'
import type { ModelInfo } from '@app/core/types'
import type { DownloadItem } from '@app/core/types'

export interface CoreRequest {
  url: string
  method: string
  authorization: string | null
  /** The JSON-parsed request body; undefined when there is none. A multipart body is its text fields. */
  body: unknown
  /** The file parts of a multipart body; [] for any other body. */
  files: { field: string; filename: string; text: string }[]
}

type Handler = (request: CoreRequest) => { status?: number; body?: unknown }

export type ConfigSection = 'engine.llamaserver' | 'provider.llamacpp' | 'chat' | 'search' | 'api' | 'catalog'

export interface ConfigEntry {
  rev: number
  value: unknown
  effective?: unknown
}

export interface FakeCoreHttp {
  fetch: typeof fetch
  /** JSON answer for a method and path (default method GET, status 200); unknown paths answer 404 not_found. */
  answer(path: string, body: unknown, options?: { method?: string; status?: number }): void
  /** Answers method + path with whatever handler returns; replaces the default and any earlier answer. */
  respond(method: string, path: string, handler: Handler): void
  /** Sets the entry GET /api/config/<section> answers and PUT compares with. */
  setConfig(section: ConfigSection, entry: ConfigEntry): void
  /** Sends one frame to every open /api/events stream. */
  push(frame: { event?: 'hello'; data: unknown }): void
  /** Sends several frames as one chunk (one read) to every open /api/events stream. */
  pushChunk(frames: Frame[]): void
  /** Sets GET /api/models and sends model.state (retained, no seq) to open streams; new streams get it after hello. */
  setModels(models: ModelInfo[]): void
  /** Same for GET /api/downloads and download.progress. */
  setDownloads(items: DownloadItem[]): void
  /** Ends every open stream, as a core that went away. */
  endStreams(): void
  /** What GET /api/models/{id}/fit answers; default 32768 tokens that fit on the GPU. */
  fit: Choice
  /** Every request seen. */
  requests: CoreRequest[]
  openStreams(): number
  /** Whether the current provider's key is saved: what GET /api/search answers, set by PUT and DELETE /api/search/keys/{provider}. */
  searchKeySet: boolean
  /** What GET /api/hf answers as the token; PUT /api/hf/token sets 'saved', DELETE /api/hf/token 'none'. */
  hfToken: 'none' | 'saved'
  /** What GET /api/api answers; default off, port 11435, not listening, no key yet. */
  localApi: LocalApiStatus
  /** The hello each new stream starts with; default { log: 'log-1', head: 0, reset: false }. */
  hello: { log: string; head: number; reset: boolean }
}

/**
 * The query of each GET /api/models/{id}/fit seen, as context and placement (and kvCache when the request had it):
 * what the window asked about.
 */
export const fitQueries = (
  fake: FakeCoreHttp
): { context: string | null; placement: string | null; kvCache?: string }[] =>
  fake.requests
    .map((request) => new URL(request.url))
    .filter((url) => /^\/api\/models\/[^/]+\/fit$/.test(url.pathname))
    .map((url) => ({
      context: url.searchParams.get('context'),
      placement: url.searchParams.get('placement'),
      ...(url.searchParams.has('kvCache') && { kvCache: url.searchParams.get('kvCache') ?? '' })
    }))

/**
 * The requests that change something (not GET), as method, path and body: what tests assert the window sent. Without
 * the DELETE /api/chats/temporary each window sends once at its start (temporaryChat.test.ts reads `requests`).
 */
export const coreWrites = (fake: FakeCoreHttp): { method: string; path: string; body: unknown }[] =>
  fake.requests
    .filter((request) => request.method !== 'GET')
    .map((request) => ({ method: request.method, path: new URL(request.url).pathname, body: request.body }))
    .filter(({ path }) => path !== '/api/chats/temporary')

type Frame = { event?: 'hello'; data: unknown }

const encoder = new TextEncoder()

const encodeFrame = (frame: Frame): Uint8Array =>
  encoder.encode(`${frame.event ? `event: ${frame.event}\n` : ''}data: ${JSON.stringify(frame.data)}\n\n`)

// A Node Blob in tests (jsdom's cannot be streamed), so not an instanceof check.
const isBlob = (body: unknown): body is Blob =>
  typeof body === 'object' && body !== null && 'arrayBuffer' in body && 'type' in body

function reply(status: number, body: unknown): Response {
  if (body === undefined) return new Response(null, { status })
  // A string is a text body as it is (an attachment's content); everything else is JSON.
  if (isBlob(body)) return new Response(body, { status, headers: { 'content-type': body.type } })
  if (typeof body === 'string')
    return new Response(body, { status, headers: { 'content-type': 'text/plain' } })
  return new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } })
}

/** The request's body text, or null when it has none; only a Request's body has to be awaited. */
function bodyText(input: RequestInfo | URL, init?: RequestInit): string | Promise<string> | null {
  if (typeof init?.body === 'string') return init.body
  if (input instanceof Request && input.body !== null) return input.clone().text()
  return null
}

/** The parts of a multipart body: text fields by name, and the file parts (those with a filename) apart. */
function multipartParts(
  text: string,
  boundary: string
): { fields: Record<string, string>; files: CoreRequest['files'] } {
  const fields: Record<string, string> = {}
  const files: CoreRequest['files'] = []
  for (const part of text.split(`--${boundary}`)) {
    const split = part.indexOf('\r\n\r\n')
    if (split < 0) continue
    const head = part.slice(0, split)
    const name = /name="([^"]*)"/i.exec(head)?.[1]
    if (name === undefined) continue
    const content = part.slice(split + 4).replace(/\r\n$/, '')
    const filename = /filename="([^"]*)"/i.exec(head)?.[1]
    if (filename === undefined) fields[name] = content
    else files.push({ field: name, filename, text: content })
  }
  return { fields, files }
}

const parseBody = (
  text: string | null,
  contentType: string | null
): { body: unknown; files: CoreRequest['files'] } => {
  if (text === null || text === '') return { body: undefined, files: [] }
  const boundary = /^multipart\/form-data;.*boundary=("?)([^";]+)\1/i.exec(contentType ?? '')?.[2]
  if (boundary === undefined) return { body: JSON.parse(text), files: [] }
  const { fields, files } = multipartParts(text, boundary)
  return { body: fields, files }
}

/** The parts of a fetch call the fake needs, whether it got a Request (RTK Query) or a URL and init. */
function describeCall(
  input: RequestInfo | URL,
  init?: RequestInit
): Omit<CoreRequest, 'body' | 'files'> & { signal: AbortSignal | null; contentType: string | null } {
  const request = input instanceof Request ? input : null
  const url = request ? request.url : input instanceof URL ? input.href : String(input)
  const headers = new Headers(init?.headers ?? request?.headers)
  return {
    url,
    method: (init?.method ?? request?.method ?? 'GET').toUpperCase(),
    authorization: headers.get('Authorization'),
    contentType: headers.get('Content-Type') ?? request?.headers.get('Content-Type') ?? null,
    signal: init?.signal ?? request?.signal ?? null
  }
}

const retainedEvent = (type: string, data: unknown): Frame => ({
  data: { type, v: 1, stream: 'system', time: 0, data }
})

/** What core answers the window's writes when a test scripts nothing else. */
const defaultWrites: { method: string; path: RegExp; status: number; body?: unknown }[] = [
  { method: 'POST', path: /^\/api\/models\/[^/]+\/load$/, status: 200, body: { status: 'ready' } },
  { method: 'POST', path: /^\/api\/models\/[^/]+\/unload$/, status: 202, body: { status: 'stopped' } },
  { method: 'POST', path: /^\/api\/downloads$/, status: 202, body: { status: 'accepted' } },
  { method: 'DELETE', path: /^\/api\/downloads\/[^/]+$/, status: 202, body: { status: 'accepted' } },
  { method: 'POST', path: /^\/api\/downloads\/[^/]+\/resume$/, status: 202, body: { status: 'accepted' } },
  { method: 'POST', path: /^\/api\/downloads\/[^/]+\/pause$/, status: 202, body: { status: 'accepted' } },
  { method: 'POST', path: /^\/api\/catalog\/[^/]+\/remove$/, status: 204 },
  { method: 'DELETE', path: /^\/api\/chats\/temporary$/, status: 204 }
]

export function createFakeCoreHttp(): FakeCoreHttp {
  let models: ModelInfo[] = []
  let downloads: DownloadItem[] = []
  // core's defaults at rev 1 until a test sets something else.
  const config = new Map<string, ConfigEntry>([
    ['engine.llamaserver', { rev: 1, value: { ...defaultEngineSettings } }],
    ['provider.llamacpp', { rev: 1, value: { ...defaultLlamacppSettings } }],
    ['search', { rev: 1, value: { provider: 'duckduckgo', searxngUrl: null } }],
    ['api', { rev: 1, value: { enabled: false, port: 11435 } }],
    ['catalog', { rev: 1, value: { autoRefresh: false } }]
  ])
  const handlers = new Map<string, Handler>()
  const streams = new Set<ReadableStreamDefaultController<Uint8Array>>()

  function openStream(signal: AbortSignal | null): Response {
    let controller: ReadableStreamDefaultController<Uint8Array> | undefined
    const body = new ReadableStream<Uint8Array>({
      start(c) {
        controller = c
        streams.add(c)
        c.enqueue(encodeFrame({ event: 'hello', data: fake.hello }))
        c.enqueue(encodeFrame(retainedEvent('model.state', { models })))
        c.enqueue(encodeFrame(retainedEvent('download.progress', { items: downloads })))
      },
      cancel() {
        if (controller) streams.delete(controller)
      }
    })
    signal?.addEventListener('abort', () => {
      if (!controller || !streams.delete(controller)) return
      controller.error(new DOMException('The request was aborted', 'AbortError'))
    })
    return new Response(body, { status: 200, headers: { 'content-type': 'text/event-stream' } })
  }

  function putConfig(section: string, current: ConfigEntry, request: CoreRequest): Response {
    const { rev, value } = (request.body ?? {}) as { rev?: number; value?: unknown }
    if (rev !== current.rev || value === undefined) {
      return reply(409, {
        error: 'config_conflict',
        message: 'the section changed since it was read',
        current
      })
    }
    const next = { ...current, rev: current.rev + 1, value }
    config.set(section, next)
    return reply(200, next)
  }

  const fake: FakeCoreHttp = {
    requests: [],
    fit: {
      context: 32768,
      capped: false,
      fit: 'fits',
      placement: 'gpu',
      ramBytes: 0,
      vramBytes: 4 * 1024 ** 3,
      tokensPerSecond: 0,
      source: 'estimate'
    },
    hello: { log: 'log-1', head: 0, reset: false },
    searchKeySet: false,
    hfToken: 'none',
    localApi: { enabled: false, port: 11435, listening: false, keySet: false },
    fetch: async (input, init) => {
      const { signal, contentType, ...described } = describeCall(input, init)
      // Awaiting only when there is a body keeps a GET as quick as core's other answers (the stream tests count turns).
      const text = bodyText(input, init)
      const call: CoreRequest = {
        ...described,
        ...parseBody(typeof text === 'string' || text === null ? text : await text, contentType)
      }
      fake.requests.push(call)
      if (signal?.aborted) throw new DOMException('The request was aborted', 'AbortError')
      const path = new URL(call.url).pathname
      const handler = handlers.get(`${call.method} ${path}`)
      if (handler) {
        const answer = handler(call)
        return reply(answer.status ?? 200, answer.body)
      }
      if (call.method === 'GET' && path === '/api/search') {
        const { provider, searxngUrl } = config.get('search')?.value as SearchSettings
        const needsKey = provider === 'brave' || provider === 'google' || provider === 'tavily'
        const keySet = needsKey && fake.searchKeySet
        return reply(200, {
          provider,
          searxngUrl,
          keySet,
          ready: keySet || !needsKey
        })
      }
      if (call.method === 'PUT' && path.startsWith('/api/search/keys/')) {
        fake.searchKeySet = true
        return reply(204, undefined)
      }
      if (call.method === 'DELETE' && path.startsWith('/api/search/keys/')) {
        fake.searchKeySet = false
        return reply(204, undefined)
      }
      if (call.method === 'GET' && path === '/api/api') return reply(200, fake.localApi)
      if (call.method === 'GET' && path === '/api/hf') return reply(200, { token: fake.hfToken })
      if (call.method === 'PUT' && path === '/api/hf/token') {
        fake.hfToken = 'saved'
        return reply(204, undefined)
      }
      if (call.method === 'DELETE' && path === '/api/hf/token') {
        fake.hfToken = 'none'
        return reply(204, undefined)
      }
      if (call.method === 'POST' && path === '/api/search/test')
        return reply(200, { ok: true, message: 'Search works.' })
      if (call.method === 'GET' && /^\/api\/models\/[^/]+\/fit$/.test(path)) return reply(200, fake.fit)
      if (call.method === 'GET' && path === '/api/events') return openStream(signal)
      // The sidebar always asks for the chat list: no chats unless a test answers it.
      if (call.method === 'GET' && path === '/api/chats') return reply(200, { seq: 0, chats: [] })
      // It asks for the projects too.
      if (call.method === 'GET' && path === '/api/projects') return reply(200, { seq: 0, projects: [] })
      // And a project's page for its files.
      if (call.method === 'GET' && /^\/api\/projects\/[^/]+\/files$/.test(path))
        return reply(200, { files: [], maxFiles: 50, maxTokens: 3_000_000 })
      const section = path.startsWith('/api/config/') ? path.slice('/api/config/'.length) : ''
      const entry = config.get(section)
      if (entry && call.method === 'GET') return reply(200, entry)
      if (entry && call.method === 'PUT') return putConfig(section, entry, call)
      const write = defaultWrites.find((route) => route.method === call.method && route.path.test(path))
      if (write) return reply(write.status, write.body)
      return reply(404, { error: 'not_found', message: `no route for ${call.method} ${path}` })
    },
    answer: (path, body, options = {}) => {
      const status = options.status ?? 200
      fake.respond(options.method ?? 'GET', path, () => ({ status, body }))
    },
    respond: (method, path, handler) => {
      handlers.set(`${method.toUpperCase()} ${path}`, handler)
    },
    setConfig: (section, entry) => {
      config.set(section, entry)
    },
    setModels: (list) => {
      models = list
      fake.answer('/api/models', { models })
      fake.push(retainedEvent('model.state', { models }))
    },
    setDownloads: (items) => {
      downloads = items
      fake.answer('/api/downloads', { items })
      fake.push(retainedEvent('download.progress', { items }))
    },
    push: (frame) => {
      const bytes = encodeFrame(frame)
      streams.forEach((stream) => stream.enqueue(bytes))
    },
    pushChunk: (frames) => {
      const parts = frames.map(encodeFrame)
      const bytes = new Uint8Array(parts.reduce((sum, part) => sum + part.length, 0))
      let at = 0
      for (const part of parts) {
        bytes.set(part, at)
        at += part.length
      }
      streams.forEach((stream) => stream.enqueue(bytes))
    },
    endStreams: () => {
      streams.forEach((stream) => stream.close())
      streams.clear()
    },
    openStreams: () => streams.size
  }
  return fake
}
