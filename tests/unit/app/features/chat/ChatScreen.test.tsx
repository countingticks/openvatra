import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { Provider } from 'react-redux'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type {
  BranchedFrom,
  ChatBody,
  Event,
  MessageStats,
  RunSnapshot,
  Transcript,
  TranscriptItem
} from '@app/core/generated'
import type { ModelInfo } from '@app/core/types'
import { ChatScreen } from '@app/features/chat'
import { PlatformProvider } from '@app/platform/PlatformProvider'
import { navigated, selectCanGoBack, selectRoute, sidebarToggled } from '@app/store/uiSlice'
import { coreWrites } from '../../../fakeCoreHttp'
import { endFakeFrames } from '../../../endFakeFrames'
import { renderWithStore } from '../../../renderWithStore'
import { showHint } from '../../../showHint'

// Records each markdown parse, so a test can tell which answers re-rendered.
const parsed = vi.hoisted(() => ({ texts: [] as string[] }))
vi.mock('react-markdown', async (importOriginal) => {
  const real = await importOriginal<typeof import('react-markdown')>()
  const Real = real.default
  return {
    ...real,
    default: (props: React.ComponentProps<typeof Real>) => {
      parsed.texts.push(String(props.children))
      return Real(props)
    }
  }
})

const model = (id: string, overrides: Partial<ModelInfo> = {}): ModelInfo => ({
  id,
  state: 'stopped',
  busy: false,
  sizeBytes: 1024 ** 3,
  kind: 'chat',
  context: null,
  moe: false,
  name: id,
  quant: null,
  tags: [],
  memory: null,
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

const stats: MessageStats = {
  promptTokens: 10,
  answerTokens: 2,
  exact: true,
  tokensPerSecond: 0,
  firstTokenMs: 0,
  durationMs: 0,
  contextSize: 4096,
  reasoningMs: 0
}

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
  parts: [{ kind: 'text', text }],
  stats,
  partial: false
})

const transcript = (overrides: Partial<Transcript> = {}): Transcript => ({
  seq: 0,
  items: [],
  runs: [],
  activeRun: null,
  context: { used: 0, size: 0, parts: { system: 0, messages: 0, messageCount: 0, search: 0, files: 0 } },
  ...overrides
})

const chatBody = (title = 'Quantization formats', branchedFrom?: BranchedFrom | null): ChatBody => ({
  seq: 0,
  chat: {
    id: 'c1',
    title,
    titleSource: 'auto',
    model: 'tiny',
    updatedAt: 0,
    ...(branchedFrom !== undefined ? { branchedFrom } : {})
  }
})

const event = (type: string, seq: number | undefined, data: object, stream = 'run:r1'): Event =>
  ({ type, stream, seq, v: 1, time: 0, data }) as Event

const message = (): HTMLElement => screen.getByRole('textbox', { name: 'Message' })
const conversation = (): HTMLElement => screen.getByRole('log', { name: 'Conversation' })
const runPosts = (http: ReturnType<typeof renderWithStore>['coreHttp']): unknown[] =>
  coreWrites(http)
    .filter((write) => write.method === 'POST' && write.path === '/api/runs')
    .map((write) => write.body)

interface Options {
  /** Opens this chat (its transcript and chat entry answer as given); omitted: a new chat. */
  open?: { transcript?: Transcript; chat?: ChatBody }
  models?: ModelInfo[]
  storage?: Record<string, string>
}

function show(options: Options = {}): ReturnType<typeof renderWithStore> & {
  push(...events: Event[]): Promise<void>
} {
  const saved = options.open ? { lastRoute: 'chat/c1' } : {}
  const rendered = renderWithStore(<ChatScreen showWelcome={false} />, saved, {
    models: options.models ?? [model('tiny')],
    storage: options.storage
  })
  const { coreHttp } = rendered
  coreHttp.answer('/api/chats/c1', options.open?.chat ?? chatBody())
  coreHttp.answer('/api/chats/c1/messages', options.open?.transcript ?? transcript())
  coreHttp.respond('POST', '/api/runs', () => ({
    status: 202,
    body: { runId: 'r1', time: 0, chatId: 'c1', seq: 1 }
  }))
  coreHttp.respond('POST', '/api/runs/r1/stop', () => ({ status: 204 }))
  coreHttp.respond('POST', '/api/runs/r1/resume', () => ({ status: 204 }))
  const push = async (...events: Event[]): Promise<void> => {
    await waitFor(() => expect(coreHttp.openStreams()).toBeGreaterThan(0))
    act(() => events.forEach((data) => coreHttp.push({ data })))
  }
  return { ...rendered, push }
}

async function type(text: string): Promise<void> {
  fireEvent.change(message(), { target: { value: text } })
}

const enter = (init: object = {}): boolean => fireEvent.keyDown(message(), { key: 'Enter', ...init })

const nextFrame = (): void => {
  act(() => {
    vi.advanceTimersToNextFrame()
  })
}

describe('ChatScreen', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['requestAnimationFrame', 'cancelAnimationFrame'] })
  })

  afterEach(() => {
    endFakeFrames()
    vi.restoreAllMocks()
  })

  it('a send with a quote posts it', async () => {
    const { coreHttp } = show({ storage: { 'chat.quotes:new': JSON.stringify(['q']) } })
    await screen.findByRole('button', { name: /^Model: tiny,/ })

    await type('Explain')
    enter()

    await waitFor(() =>
      expect(runPosts(coreHttp)).toEqual([
        { requestId: expect.any(String), text: 'Explain', model: 'tiny', quotes: [{ text: 'q' }] }
      ])
    )
  })

  it('sends the stored options of a new chat with its first message and forgets them', async () => {
    const options = { thinking: false, effort: 'high', preset: 'precise', instructions: 'Be brief' }
    const { coreHttp, platform } = show({ storage: { 'chat.options:new': JSON.stringify(options) } })
    await screen.findByRole('button', { name: /^Model: tiny,/ })

    await type('hi')
    enter()

    await waitFor(() =>
      expect(runPosts(coreHttp)).toEqual([
        { requestId: expect.any(String), text: 'hi', model: 'tiny', options }
      ])
    )
    await waitFor(() => expect(platform.storage.values.has('chat.options:new')).toBe(false))
  })

  it('sends no options for a new chat that has none stored', async () => {
    const { coreHttp } = show()
    await screen.findByRole('button', { name: /^Model: tiny,/ })

    await type('hi')
    enter()

    await waitFor(() => expect(runPosts(coreHttp)).toHaveLength(1))
    expect(runPosts(coreHttp)[0]).not.toHaveProperty('options')
  })

  it('sends the ids of the done files with the message, and no attachments without files', async () => {
    const { coreHttp } = show()
    coreHttp.respond('POST', '/api/attachments', () => ({
      status: 201,
      body: { id: 'a1', kind: 'text', mime: 'text/plain', name: 'notes.txt', size: 2048, tokens: 512 }
    }))
    await screen.findByRole('button', { name: /^Model: tiny,/ })

    await type('plain')
    enter()
    await waitFor(() => expect(runPosts(coreHttp)).toHaveLength(1))
    expect(runPosts(coreHttp)[0]).not.toHaveProperty('attachments')

    const input = document.querySelector('input[type="file"]')
    fireEvent.change(input as HTMLInputElement, {
      target: { files: [new File(['hello'], 'notes.txt', { type: 'text/plain' })] }
    })
    await screen.findByText('notes.txt')
    await type('with a file')
    enter()

    await waitFor(() => expect(runPosts(coreHttp)).toHaveLength(2))
    expect(runPosts(coreHttp)[1]).toMatchObject({ text: 'with a file', attachments: ['a1'] })
  })

  describe('dropping files', () => {
    const textFile = (): File => new File(['hello'], 'notes.txt', { type: 'text/plain' })
    const dragging = (...types: string[]): { dataTransfer: object } => ({
      dataTransfer: { types, files: [], dropEffect: 'none' }
    })

    it('shows "Drop to attach" while a file is over the chat, and hides it on leaving', async () => {
      show()
      const root = (await screen.findByRole('log', { name: 'Conversation' })).closest('div.relative')
      if (!(root instanceof HTMLElement)) throw new Error('no chat root')

      fireEvent.dragEnter(root, dragging('Files'))
      expect(screen.getByText('Drop to attach')).toBeInTheDocument()

      fireEvent.dragLeave(root, dragging('Files'))
      expect(screen.queryByText('Drop to attach')).toBeNull()
    })

    it('shows nothing for a drag of text', async () => {
      show()
      const root = (await screen.findByRole('log', { name: 'Conversation' })).closest('div.relative')
      if (!(root instanceof HTMLElement)) throw new Error('no chat root')

      fireEvent.dragEnter(root, dragging('text/plain'))

      expect(screen.queryByText('Drop to attach')).toBeNull()
    })

    it('uploads a dropped file and shows its chip', async () => {
      const { coreHttp } = show()
      coreHttp.respond('POST', '/api/attachments', () => ({
        status: 201,
        body: { id: 'a1', kind: 'text', mime: 'text/plain', name: 'notes.txt', size: 2048, tokens: 512 }
      }))
      const root = (await screen.findByRole('log', { name: 'Conversation' })).closest('div.relative')
      if (!(root instanceof HTMLElement)) throw new Error('no chat root')
      await screen.findByRole('button', { name: /^Model: tiny,/ })

      fireEvent.dragEnter(root, dragging('Files'))
      fireEvent.drop(root, { dataTransfer: { types: ['Files'], files: [textFile()] } })

      expect(screen.queryByText('Drop to attach')).toBeNull()
      expect(await screen.findByText('notes.txt')).toBeInTheDocument()
      await waitFor(() => expect(screen.queryByRole('status', { name: /Uploading/ })).toBeNull())
    })
  })

  it('starts a new chat with the first chat model, then shows it in place', async () => {
    const { coreHttp, store, push } = show()
    await screen.findByRole('button', { name: /^Model: tiny,/ })
    expect(message()).toHaveAttribute('placeholder', 'Ask anything…')

    await type('hi')
    enter()

    await waitFor(() =>
      expect(runPosts(coreHttp)).toEqual([{ requestId: expect.any(String), text: 'hi', model: 'tiny' }])
    )
    await waitFor(() => expect(selectRoute(store.getState())).toEqual({ tab: 'chat', chatId: 'c1' }))
    expect(selectCanGoBack(store.getState())).toBe(false)
    await waitFor(() => expect(message()).toHaveAttribute('placeholder', 'Reply…'))

    await push(
      event('run.queued', 1, { chatId: 'c1', profile: 'chat', model: 'tiny' }),
      event('input.received', 2, { chatId: 'c1', requestId: 'x', text: 'hi' })
    )
    expect(await within(conversation()).findByText('hi')).toBeInTheDocument()
  })

  it("shows nothing of the first chat while another chat's messages are on their way", async () => {
    const { coreHttp, store } = show({
      open: { transcript: transcript({ seq: 2, items: [input(1, 'first'), answer(2, 'earlier answer')] }) }
    })
    await within(conversation()).findByText('earlier answer')
    expect(await screen.findByRole('heading', { name: 'Quantization formats' })).toBeInTheDocument()

    let release = (): void => {}
    const opened = new Promise<void>((resolve) => {
      release = resolve
    })
    const original = coreHttp.fetch
    vi.stubGlobal('fetch', (async (input, init) => {
      const url = input instanceof Request ? input.url : String(input)
      if (new URL(url).pathname.startsWith('/api/chats/c2')) await opened
      return original(input, init)
    }) as typeof fetch)
    coreHttp.answer('/api/chats/c2', {
      seq: 0,
      chat: { id: 'c2', title: 'Second chat', titleSource: 'auto', model: 'tiny', updatedAt: 0 }
    })
    coreHttp.answer(
      '/api/chats/c2/messages',
      transcript({ seq: 1, items: [input(1, 'other question')], runs: [] })
    )

    act(() => {
      store.dispatch(navigated({ tab: 'chat', chatId: 'c2' }))
    })

    await waitFor(() => expect(screen.queryByText('earlier answer')).not.toBeInTheDocument())
    expect(screen.queryByRole('heading', { name: 'Quantization formats' })).not.toBeInTheDocument()

    release()
    expect(await within(conversation()).findByText('other question')).toBeInTheDocument()
  })

  it.each([
    ['installed', 'big', /^Model: big,/],
    ['not installed', 'gone', /^Model: tiny,/]
  ])('uses chat.lastModel when it is %s, else the first model', async (_case, lastModel, name) => {
    const rendered = renderWithStore(
      <ChatScreen showWelcome={false} />,
      {},
      {
        models: [model('tiny'), model('big')]
      }
    )
    rendered.coreHttp.setConfig('chat', { rev: 1, value: { lastModel } })

    expect(await screen.findByRole('button', { name })).toBeInTheDocument()
  })

  it.each([
    ['big', 'big', 'big'],
    [null, 'big', 'tiny'],
    ['big', 'tiny', 'tiny']
  ])(
    'shows the fallback for a saved chat whose model is gone (lastModel %s, chat model %s)',
    async (lastModel, chatModel, expected) => {
      const { coreHttp } = show({
        open: {
          chat: { ...chatBody(), chat: { ...chatBody().chat, model: chatModel === 'tiny' ? 'tiny' : 'gone' } }
        },
        models: [model('tiny'), model('big')]
      })
      coreHttp.setConfig('chat', { rev: 1, value: { lastModel } })

      expect(
        await screen.findByRole('button', { name: new RegExp(`^Model: ${expected},`) })
      ).toBeInTheDocument()
    }
  )

  it('keeps a saved chat model when no chat model is installed', async () => {
    show({
      open: { chat: { ...chatBody(), chat: { ...chatBody().chat, model: 'gone' } } },
      models: []
    })

    expect(await screen.findByRole('button', { name: /^Model: gone,/ })).toBeInTheDocument()
  })

  it('grows the context while an answer streams, then shows the exact number', async () => {
    const running = run({ state: 'running' })
    const { push } = show({
      open: {
        transcript: transcript({
          seq: 3,
          items: [input(2, 'hi')],
          runs: [running],
          activeRun: running,
          context: {
            used: 3174,
            size: 32768,
            parts: { system: 0, messages: 0, messageCount: 0, search: 0, files: 0 }
          }
        })
      }
    })
    await screen.findByText('3.1k / 32k')

    await push(
      event('run.started', 4, { chatId: 'c1' }),
      event('message.delta', undefined, { text: 'x'.repeat(35), n: 10 })
    )
    await waitFor(() => {
      nextFrame()
      expect(
        screen.getByRole('button', { name: 'Context: 3,184 of 32,768 tokens used. Show details' })
      ).toBeInTheDocument()
    })

    await push(
      event('message.completed', 5, {
        chatId: 'c1',
        parts: [{ kind: 'text', text: 'x'.repeat(35) }],
        stats: { ...stats, promptTokens: 3200, answerTokens: 50, contextSize: 32768 },
        partial: false
      }),
      {
        type: 'chat.context',
        stream: 'chat:c1',
        v: 1,
        time: 0,
        data: {
          chatId: 'c1',
          used: 3250,
          size: 32768,
          parts: { system: 0, messages: 3250, messageCount: 2, search: 0, files: 0 }
        }
      } as Event
    )
    await waitFor(() => {
      nextFrame()
      expect(
        screen.getByRole('button', { name: 'Context: 3,250 of 32,768 tokens used. Show details' })
      ).toBeInTheDocument()
    })
  })

  it.each([
    ['a new chat', {}, 'Ask anything…'],
    ['a saved chat', { open: {} }, 'Reply…']
  ])('words the message box for %s', async (_case, options, placeholder) => {
    show(options)
    expect(await screen.findByRole('textbox', { name: 'Message' })).toHaveAttribute(
      'placeholder',
      placeholder
    )
  })

  it('adds a line with Shift+Enter and never sends blank text', async () => {
    const { coreHttp } = show()
    await screen.findByRole('button', { name: /^Model: tiny,/ })

    await type('a')
    expect(enter({ shiftKey: true })).toBe(true)
    await type('a\nb')
    await type('   \n ')
    enter()

    await act(async () => {})
    expect(runPosts(coreHttp)).toEqual([])
    expect(screen.queryByRole('button', { name: 'Send (Enter)' })).not.toBeInTheDocument()
  })

  it('stops a running answer from the button and Esc, and queues what Enter sends', async () => {
    const running = run({ state: 'running' })
    const { coreHttp } = show({
      open: {
        transcript: transcript({ seq: 3, items: [input(2, 'hi')], runs: [running], activeRun: running })
      }
    })
    const stop = await screen.findByRole('button', { name: 'Stop (Esc)' })
    expect(stop).not.toHaveAttribute('title')
    expect(await showHint(stop)).toHaveTextContent('StopEsc')

    fireEvent.click(stop)
    fireEvent.keyDown(message(), { key: 'Escape' })
    await type('more')
    expect(screen.getByRole('button', { name: 'Stop (Esc)' })).toBeInTheDocument()
    enter()

    await waitFor(() =>
      expect(coreWrites(coreHttp).map((write) => write.path)).toEqual([
        '/api/runs/r1/stop',
        '/api/runs/r1/stop',
        '/api/runs'
      ])
    )
    expect(runPosts(coreHttp)).toEqual([{ requestId: expect.any(String), text: 'more', chatId: 'c1' }])
  })

  it("shows core's message when the send fails, keeps the text, and clears it on edit", async () => {
    const { coreHttp } = show()
    coreHttp.respond('POST', '/api/runs', () => ({
      status: 409,
      body: { error: 'no_chat_model', message: 'Install a chat model first.' }
    }))
    await screen.findByRole('button', { name: /^Model: tiny,/ })

    await type('hi')
    enter()

    expect(await screen.findByRole('alert')).toHaveTextContent('Install a chat model first.')
    expect(message()).toHaveValue('hi')
    await type('hi!')
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('restores the new-chat draft after a re-render and clears it after the send', async () => {
    const rendered = show()
    const { platform, store, unmount, coreHttp } = rendered
    await screen.findByRole('button', { name: /^Model: tiny,/ })
    await type('half a thought')
    unmount()

    render(
      <PlatformProvider platform={platform.platform}>
        <Provider store={store}>
          <ChatScreen showWelcome={false} />
        </Provider>
      </PlatformProvider>
    )
    expect(message()).toHaveValue('half a thought')
    enter()

    await waitFor(() => expect(runPosts(coreHttp)).toHaveLength(1))
    await waitFor(() => expect(platform.storage.values.has('chat.draft:new')).toBe(false))
    expect(message()).toHaveValue('')
  })

  it('lands on a new chat when the saved chat no longer exists', async () => {
    const { coreHttp, store } = renderWithStore(<ChatScreen showWelcome={false} />, { lastRoute: 'chat/c9' })
    coreHttp.answer(
      '/api/chats/c9/messages',
      { error: 'chat_not_found', message: 'No such chat.' },
      { status: 404 }
    )

    await waitFor(() => expect(selectRoute(store.getState())).toEqual({ tab: 'chat' }))
    expect(screen.getByRole('heading', { level: 1, name: 'New chat' })).toBeInTheDocument()
  })

  it("shows the chat's title, and New chat without one", async () => {
    const { store } = show({ open: {} })
    expect(await screen.findByRole('heading', { level: 1, name: 'Quantization formats' })).toBeInTheDocument()

    act(() => {
      store.dispatch(navigated({ tab: 'chat' }))
    })
    expect(screen.getByRole('heading', { level: 1, name: 'New chat' })).toBeInTheDocument()
  })

  it('marks the title header open or closed with the sidebar, never with an inline padding', async () => {
    const { store } = show({ open: {} })
    const header = (await screen.findByRole('heading', { level: 1, name: 'Quantization formats' }))
      .parentElement!
    expect(header).toHaveAttribute('data-sidebar', 'open')

    act(() => {
      store.dispatch(sidebarToggled())
    })
    expect(header).toHaveAttribute('data-sidebar', 'closed')

    act(() => {
      store.dispatch(sidebarToggled())
    })
    expect(header).toHaveAttribute('data-sidebar', 'open')
    expect(header.style.paddingLeft).toBe('')
  })

  it('announces "Answer finished" once an answer completes, not what was there on opening', async () => {
    const running = run({ state: 'running' })
    const { push } = show({
      open: {
        transcript: transcript({
          seq: 4,
          items: [input(1, 'first'), answer(2, 'earlier answer'), input(4, 'second')],
          runs: [running],
          activeRun: running
        })
      }
    })
    await within(conversation()).findByText('earlier answer')
    expect(screen.getByRole('status')).toHaveTextContent('')

    await push(
      event('message.completed', 5, {
        chatId: 'c1',
        parts: [{ kind: 'text', text: 'new answer' }],
        stats,
        partial: false
      })
    )

    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('Answer finished'))
  })

  it('offers Scroll to latest while scrolled away', async () => {
    const running = run({ state: 'running' })
    const { push } = show({
      open: {
        transcript: transcript({
          seq: 4,
          items: [input(1, 'first'), answer(2, 'earlier answer'), input(4, 'second')],
          runs: [running],
          activeRun: running
        })
      }
    })
    await within(conversation()).findByText('earlier answer')
    Object.defineProperty(conversation(), 'scrollHeight', { value: 2000, configurable: true })
    Object.defineProperty(conversation(), 'clientHeight', { value: 400, configurable: true })
    conversation().scrollTop = 0
    fireEvent.scroll(conversation())

    expect(await screen.findByRole('button', { name: 'Scroll to latest' })).toBeInTheDocument()

    await push(
      event('message.completed', 5, {
        chatId: 'c1',
        parts: [{ kind: 'text', text: 'new answer' }],
        stats,
        partial: false
      }),
      event('run.finished', 6, { chatId: 'c1', state: 'done' })
    )

    expect(await screen.findByRole('button', { name: 'Scroll to latest' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Scroll to latest, new text below' })).not.toBeInTheDocument()
  })

  it("announces a failed run's message", async () => {
    const running = run({ state: 'running' })
    const { push } = show({
      open: {
        transcript: transcript({ seq: 2, items: [input(2, 'hi')], runs: [running], activeRun: running })
      }
    })
    await within(conversation()).findByText('hi')

    await push(
      event('run.finished', 3, {
        chatId: 'c1',
        state: 'failed',
        error: { code: 'backend_failed', message: 'The model stopped answering.' }
      })
    )

    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('The model stopped answering.'))
  })

  it('shows Ember thinking once the run starts and streaming at the first text', async () => {
    const { push } = show({ open: { transcript: transcript({ seq: 2, items: [], runs: [] }) } })
    expect(await screen.findByRole('img', { name: 'Ember, idle' })).toBeInTheDocument()

    await push(
      event('run.queued', 3, { chatId: 'c1', profile: 'chat', model: 'tiny' }),
      event('input.received', 4, { chatId: 'c1', requestId: 'x', text: 'hi' }),
      event('run.started', 5, { chatId: 'c1' })
    )
    expect(await screen.findByRole('img', { name: 'Ember, thinking' })).toBeInTheDocument()

    await push(event('message.delta', undefined, { text: 'Hel', n: 1 }))
    await waitFor(() => {
      nextFrame()
      expect(screen.getByRole('img', { name: 'Ember, streaming' })).toBeInTheDocument()
    })
  })

  it('does not parse a finished answer again while the next one streams', async () => {
    const running = run({ state: 'running' })
    const { push } = show({
      open: {
        transcript: transcript({
          seq: 3,
          items: [input(1, 'hi'), answer(2, 'Earlier answer'), input(3, 'again')],
          runs: [running],
          activeRun: running
        })
      }
    })
    await screen.findByText('Earlier answer')
    await push(event('run.started', 4, { chatId: 'c1' }))
    parsed.texts.length = 0

    for (const [n, text] of ['One', ' two', ' three'].entries()) {
      await push(event('message.delta', undefined, { text, n: n + 1 }))
      nextFrame()
    }

    await waitFor(() => expect(screen.getByText('One two three')).toBeInTheDocument())
    expect(parsed.texts).not.toContain('Earlier answer')
  })

  it('picks the model of a new chat and stays open, and the first send uses it', async () => {
    const { coreHttp } = show({ models: [model('tiny'), model('m2')] })
    await screen.findByRole('button', { name: /^Model: tiny,/ })

    fireEvent.click(screen.getByRole('button', { name: /^Model:/ }))
    const popover = await screen.findByRole('dialog', { name: 'Models service' })
    fireEvent.click(within(popover).getByRole('option', { name: 'm2' }))

    await waitFor(() =>
      expect(within(popover).getByRole('option', { name: 'm2' })).toHaveAttribute('aria-selected', 'true')
    )
    expect(screen.getByRole('dialog', { name: 'Models service' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Model: m2, not loaded. Change model' })).toBeInTheDocument()
    fireEvent.keyDown(popover, { key: 'Escape' })
    await type('hi')
    enter()
    await waitFor(() =>
      expect(runPosts(coreHttp)).toEqual([{ requestId: expect.any(String), text: 'hi', model: 'm2' }])
    )
  })

  it("sets a saved chat's model through core, and shows why it could not", async () => {
    const { coreHttp } = show({ open: {}, models: [model('tiny'), model('m2')] })
    coreHttp.respond('PATCH', '/api/chats/c1', () => ({
      status: 404,
      body: { error: 'model_not_found', message: 'm2 is no longer installed.' }
    }))
    await screen.findByRole('button', { name: 'Model: tiny, not loaded. Change model' })

    fireEvent.click(screen.getByRole('button', { name: /^Model:/ }))
    const popover = await screen.findByRole('dialog', { name: 'Models service' })
    fireEvent.click(within(popover).getByRole('option', { name: 'm2' }))

    expect(await within(popover).findByRole('alert')).toHaveTextContent('m2 is no longer installed.')
    expect(coreWrites(coreHttp)).toContainEqual({
      method: 'PATCH',
      path: '/api/chats/c1',
      body: { model: 'm2' }
    })
    expect(screen.getByRole('dialog', { name: 'Models service' })).toBeInTheDocument()
  })

  it('shows how full the context is, and nothing for a new chat', async () => {
    const { store } = show({
      open: {
        transcript: transcript({
          context: {
            used: 3174,
            size: 32768,
            parts: { system: 0, messages: 0, messageCount: 0, search: 0, files: 0 }
          }
        })
      }
    })

    expect(await screen.findByText('3.1k / 32k')).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Context: 3,174 of 32,768 tokens used. Show details' })
    ).toBeInTheDocument()

    act(() => {
      store.dispatch(navigated({ tab: 'chat' }))
    })
    expect(screen.queryByRole('button', { name: /^Context:/ })).not.toBeInTheDocument()
  })

  describe('/compact', () => {
    const turns = (n: number): Transcript =>
      transcript({
        seq: 2 * n,
        items: Array.from({ length: n }, (_, i) => [
          input(2 * i + 1, `q${i}`),
          answer(2 * i + 2, `a${i}`)
        ]).flat(),
        runs: [run({ state: 'done' })],
        context: {
          used: 3000,
          size: 32768,
          parts: { system: 0, messages: 0, messageCount: 0, search: 0, files: 0 }
        }
      })
    // The chat has loaded once its context meter is there; the command needs the loaded transcript.
    const box = async (): Promise<HTMLElement> => {
      await screen.findByRole('button', { name: /^Context: / })
      return screen.findByRole('textbox', { name: 'Message' })
    }

    it('runs /compact from the composer, and shows the row as "Summarising…" once its run is queued', async () => {
      const { coreHttp, push } = show({ open: { transcript: turns(4) } })
      coreHttp.respond('POST', '/api/chats/c1/compact', () => ({
        status: 202,
        body: { runId: 'r9', time: 0, chatId: 'c1', seq: 9 }
      }))
      const field = await box()

      fireEvent.change(field, { target: { value: '/compact' } })
      fireEvent.keyDown(field, { key: 'Enter' })
      await waitFor(() =>
        expect(coreWrites(coreHttp).filter((write) => write.path === '/api/chats/c1/compact')).toHaveLength(1)
      )
      expect(field).toHaveValue('')

      await push(
        event(
          'run.queued',
          9,
          {
            chatId: 'c1',
            model: 'tiny',
            origin: 'user',
            profile: 'chat',
            requestId: 'compact:r9',
            action: 'compact'
          },
          'run:r9'
        ),
        event('compact.requested', 10, { chatId: 'c1' }, 'run:r9')
      )
      fireEvent.change(field, { target: { value: '/' } })
      const row = await screen.findByRole('option', { name: /compact/ })
      await waitFor(() => expect(row).toHaveAttribute('aria-disabled', 'true'))
      expect(row).toHaveTextContent('Summarising…')
    })

    it('is enabled while an answer runs, and Enter queues the request with an empty body', async () => {
      const running = run({ state: 'running' })
      const { coreHttp } = show({
        open: { transcript: { ...turns(4), runs: [running], activeRun: running } }
      })
      coreHttp.respond('POST', '/api/chats/c1/compact', () => ({
        status: 202,
        body: { runId: 'r1', time: 0, chatId: 'c1', seq: 9 }
      }))
      const field = await box()

      fireEvent.change(field, { target: { value: '/' } })
      const row = await screen.findByRole('option', { name: /compact/ })
      expect(row).not.toHaveAttribute('aria-disabled', 'true')
      expect(row).toHaveTextContent('Summarise after this answer')
      fireEvent.keyDown(field, { key: 'Enter' })

      await waitFor(() =>
        expect(coreWrites(coreHttp).filter((write) => write.path === '/api/chats/c1/compact')).toMatchObject([
          { body: {} }
        ])
      )
    })

    it('posts the trimmed focus of "/compact  dates "', async () => {
      const { coreHttp } = show({ open: { transcript: turns(4) } })
      coreHttp.respond('POST', '/api/chats/c1/compact', () => ({
        status: 202,
        body: { runId: 'r9', time: 0, chatId: 'c1', seq: 9 }
      }))
      const field = await box()

      fireEvent.change(field, { target: { value: '/compact  dates ' } })
      fireEvent.keyDown(field, { key: 'Enter' })

      await waitFor(() =>
        expect(coreWrites(coreHttp).filter((write) => write.path === '/api/chats/c1/compact')).toMatchObject([
          { body: { focus: 'dates' } }
        ])
      )
    })

    it('refuses a focus of 1,001 characters with a reason, and posts nothing', async () => {
      const { coreHttp } = show({ open: { transcript: turns(4) } })
      const field = await box()

      fireEvent.change(field, { target: { value: `/compact ${'x'.repeat(1001)}` } })
      const row = await screen.findByRole('option', { name: /compact/ })
      fireEvent.keyDown(field, { key: 'Enter' })

      expect(row).toHaveAttribute('aria-disabled', 'true')
      expect(row).toHaveTextContent('Focus is too long')
      expect(coreWrites(coreHttp).filter((write) => write.path === '/api/chats/c1/compact')).toEqual([])
    })

    it('shows the row disabled with a reason in a chat of three turns', async () => {
      show({ open: { transcript: turns(3) } })

      fireEvent.change(await box(), { target: { value: '/' } })

      const row = await screen.findByRole('option', { name: /compact/ })
      expect(row).toHaveAttribute('aria-disabled', 'true')
      expect(row).toHaveTextContent('Nothing to summarise yet')
    })
  })

  describe('/branch', () => {
    const two = (extra: Partial<TranscriptItem> = {}): Transcript =>
      transcript({
        seq: 4,
        items: [input(1, 'q0'), answer(2, 'a0'), input(3, 'q1'), { ...answer(4, 'a1'), ...extra }],
        runs: [run({ state: 'done' })]
      })
    const box = async (): Promise<HTMLElement> => {
      await screen.findByRole('button', { name: /^Context: / })
      return screen.findByRole('textbox', { name: 'Message' })
    }
    const branchPosts = (coreHttp: Parameters<typeof coreWrites>[0]): unknown[] =>
      coreWrites(coreHttp).filter((write) => write.path === '/api/chats/c1/branch')
    const withContext = (t: Transcript): Transcript => ({
      ...t,
      context: {
        used: 3000,
        size: 32768,
        parts: { system: 0, messages: 0, messageCount: 0, search: 0, files: 0 }
      }
    })

    it('lists /branch after /compact with its description', async () => {
      show({ open: { transcript: withContext(two()) } })
      const field = await box()

      fireEvent.change(field, { target: { value: '/' } })
      const options = await screen.findAllByRole('option')
      expect(options.map((option) => option.textContent)).toEqual([
        expect.stringContaining('compact'),
        expect.stringContaining('branch')
      ])
      expect(options[1]).toHaveTextContent('Continue in a new chat from the last answer')

      fireEvent.change(field, { target: { value: '/b' } })
      await waitFor(() => expect(screen.getAllByRole('option')).toHaveLength(1))
      expect(screen.getByRole('option')).toHaveTextContent('branch')
    })

    it("runs /branch with the last answer's seq and opens the new chat", async () => {
      const { coreHttp, store } = show({ open: { transcript: withContext(two()) } })
      coreHttp.respond('POST', '/api/chats/c1/branch', () => ({ status: 201, body: { chatId: 'c2' } }))
      const field = await box()

      fireEvent.change(field, { target: { value: '/branch' } })
      fireEvent.keyDown(field, { key: 'Enter' })

      await waitFor(() => expect(selectRoute(store.getState())).toEqual({ tab: 'chat', chatId: 'c2' }))
      expect(branchPosts(coreHttp)).toEqual([
        { method: 'POST', path: '/api/chats/c1/branch', body: { seq: 4 } }
      ])
      expect(field).toHaveValue('')
      expect(selectCanGoBack(store.getState())).toBe(true)
    })

    it('skips a failed last answer', async () => {
      const { coreHttp } = show({ open: { transcript: withContext(two({ failed: true, partial: true })) } })
      coreHttp.respond('POST', '/api/chats/c1/branch', () => ({ status: 201, body: { chatId: 'c2' } }))
      const field = await box()

      fireEvent.change(field, { target: { value: '/branch' } })
      fireEvent.keyDown(field, { key: 'Enter' })

      await waitFor(() => expect(branchPosts(coreHttp)).toMatchObject([{ body: { seq: 2 } }]))
    })

    it('is dimmed with a reason when there is no answer', async () => {
      const { coreHttp } = show({
        open: {
          transcript: withContext(
            transcript({
              seq: 2,
              items: [input(1, 'q0'), { ...answer(2, 'cut'), failed: true, partial: true }],
              runs: [run({ state: 'failed' })]
            })
          )
        }
      })
      const field = await box()

      fireEvent.change(field, { target: { value: '/branch' } })
      const row = await screen.findByRole('option', { name: /branch/ })
      fireEvent.keyDown(field, { key: 'Enter' })

      expect(row).toHaveAttribute('aria-disabled', 'true')
      expect(row).toHaveTextContent('No answer to branch from yet')
      expect(branchPosts(coreHttp)).toEqual([])
    })

    it('refuses text after /branch', async () => {
      const { coreHttp } = show({ open: { transcript: withContext(two()) } })
      const field = await box()

      fireEvent.change(field, { target: { value: '/branch foo' } })
      const row = await screen.findByRole('option', { name: /branch/ })
      fireEvent.keyDown(field, { key: 'Enter' })

      expect(row).toHaveAttribute('aria-disabled', 'true')
      expect(row).toHaveTextContent('Takes no text')
      expect(branchPosts(coreHttp)).toEqual([])
      expect(field).toHaveValue('/branch foo')
    })

    it('branches the finished answer while the next one is written', async () => {
      const running = run({ id: 'r2', state: 'running' })
      const { coreHttp, push } = show({
        open: {
          transcript: withContext(
            transcript({
              seq: 3,
              items: [input(1, 'q0'), answer(2, 'a0'), { ...input(3, 'q1'), runId: 'r2' }],
              runs: [run({ state: 'done' }), running],
              activeRun: running
            })
          )
        }
      })
      coreHttp.respond('POST', '/api/chats/c1/branch', () => ({ status: 201, body: { chatId: 'c2' } }))
      const field = await box()
      await push(
        event('run.started', 4, { chatId: 'c1' }, 'run:r2'),
        event('message.delta', undefined, { text: 'Writing', n: 1 }, 'run:r2')
      )

      fireEvent.change(field, { target: { value: '/branch' } })
      fireEvent.keyDown(field, { key: 'Enter' })

      await waitFor(() => expect(branchPosts(coreHttp)).toMatchObject([{ body: { seq: 2 } }]))
    })
  })

  it('closes the model popover when the context popover opens, and the other way round', async () => {
    show({
      open: {
        transcript: transcript({
          context: {
            used: 3174,
            size: 32768,
            parts: { system: 900, messages: 0, messageCount: 2, search: 0, files: 0 }
          }
        })
      }
    })
    // Each popover is a press outside the other; a real press is pointer events, then the click.
    const press = (target: HTMLElement): void => {
      fireEvent.pointerDown(target)
      fireEvent.mouseDown(target)
      fireEvent.pointerUp(target)
      fireEvent.mouseUp(target)
      fireEvent.click(target)
    }
    const models = (): HTMLElement | null => screen.queryByRole('dialog', { name: 'Models service' })
    const context = (): HTMLElement | null => screen.queryByRole('dialog', { name: 'Context usage' })

    await screen.findByRole('button', { name: /^Context:/ })
    fireEvent.click(screen.getByRole('button', { name: /^Model:/ }))
    await screen.findByRole('dialog', { name: 'Models service' })
    press(screen.getByRole('button', { name: /^Context:/, hidden: true }))
    await screen.findByRole('dialog', { name: 'Context usage' })
    await waitFor(() => expect(models()).not.toBeInTheDocument())

    press(screen.getByRole('button', { name: /^Model:/, hidden: true }))
    await screen.findByRole('dialog', { name: 'Models service' })
    await waitFor(() => expect(context()).not.toBeInTheDocument())
  })

  it("follows the answer's token counts into the meter", async () => {
    const running = run({ state: 'running' })
    const { push } = show({
      open: {
        transcript: transcript({
          seq: 2,
          items: [input(2, 'hi')],
          runs: [running],
          activeRun: running,
          context: {
            used: 20,
            size: 32768,
            parts: { system: 0, messages: 0, messageCount: 0, search: 0, files: 0 }
          }
        })
      }
    })
    await screen.findByText('20 / 32k')

    await push(
      event('message.completed', 3, {
        chatId: 'c1',
        parts: [{ kind: 'text', text: 'Hello' }],
        stats: { ...stats, promptTokens: 900, answerTokens: 100, contextSize: 32768 },
        partial: false
      }),
      {
        type: 'chat.context',
        stream: 'chat:c1',
        v: 1,
        time: 0,
        data: {
          chatId: 'c1',
          used: 1000,
          size: 32768,
          parts: { system: 0, messages: 1000, messageCount: 2, search: 0, files: 0 }
        }
      } as Event
    )

    expect(await screen.findByText('1000 / 32k')).toBeInTheDocument()
  })

  it('continues an interrupted run', async () => {
    const interrupted = run({ state: 'interrupted' })
    const { coreHttp } = show({
      open: {
        transcript: transcript({
          seq: 2,
          items: [input(2, 'hi')],
          runs: [interrupted],
          activeRun: interrupted
        })
      }
    })

    fireEvent.click(await screen.findByRole('button', { name: 'Continue' }))

    await waitFor(() =>
      expect(coreWrites(coreHttp)).toContainEqual({
        method: 'POST',
        path: '/api/runs/r1/resume',
        body: undefined
      })
    )
  })

  describe('a branched chat', () => {
    const open = (branchedFrom?: BranchedFrom): Options['open'] => ({
      transcript: transcript({ seq: 2, items: [input(1, 'hi'), answer(2, 'hello')], runs: [run()] }),
      chat: chatBody('Quantization formats', branchedFrom)
    })

    it('says where it came from and opens the source', async () => {
      const { store } = show({ open: open({ chatId: 'c0', title: 'Original' }) })

      const link = await within(await screen.findByRole('log', { name: 'Conversation' })).findByRole(
        'button',
        { name: 'Original' }
      )
      expect(conversation()).toHaveTextContent('Branched from')
      fireEvent.click(link)

      expect(selectRoute(store.getState())).toEqual({ tab: 'chat', chatId: 'c0' })
    })

    it('says so when the source is deleted', async () => {
      show({ open: open({ chatId: 'c0', title: null }) })

      expect(await within(conversation()).findByText('Branched from a deleted chat')).toBeInTheDocument()
      expect(within(conversation()).queryByRole('button', { name: /deleted/ })).toBeNull()
    })

    it('shows nothing for a chat that is not a branch', async () => {
      show({ open: open() })

      await within(conversation()).findByText('hello')
      expect(within(conversation()).queryByText(/Branched from/)).toBeNull()
    })
  })

  describe('redoing the last turn', () => {
    const done = (): Transcript =>
      transcript({
        seq: 3,
        items: [input(2, 'hi'), answer(3, 'old answer')],
        runs: [run()]
      })

    it('regenerates from the button, and edits with the new text', async () => {
      const { coreHttp } = show({ open: { transcript: done() } })

      fireEvent.click(await screen.findByRole('button', { name: 'Regenerate answer' }))
      await waitFor(() =>
        expect(runPosts(coreHttp)).toEqual([{ requestId: expect.any(String), chatId: 'c1', replace: 'last' }])
      )

      fireEvent.click(screen.getByRole('button', { name: 'Edit message' }))
      fireEvent.change(screen.getByRole('textbox', { name: 'Edit message' }), { target: { value: 'hello' } })
      fireEvent.click(screen.getByRole('button', { name: 'Send' }))
      await waitFor(() =>
        expect(runPosts(coreHttp)).toContainEqual({
          requestId: expect.any(String),
          chatId: 'c1',
          text: 'hello',
          replaceFrom: 'r1'
        })
      )
    })

    it('Edit of a quoted message posts replaceFrom with its quote', async () => {
      const { coreHttp } = show({
        open: {
          transcript: transcript({
            seq: 3,
            items: [{ ...input(2, 'hi'), quotes: [{ text: 'q' }] }, answer(3, 'old answer')],
            runs: [run()]
          })
        }
      })

      fireEvent.click(await screen.findByRole('button', { name: 'Edit message' }))
      fireEvent.click(screen.getByRole('button', { name: 'Send' }))
      await waitFor(() =>
        expect(runPosts(coreHttp)).toContainEqual({
          requestId: expect.any(String),
          chatId: 'c1',
          text: 'hi',
          replaceFrom: 'r1',
          quotes: [{ text: 'q' }]
        })
      )
    })

    it('Edit that keeps a file posts replaceFrom with its id', async () => {
      const file = { id: 'a1', kind: 'text' as const, mime: 'text/plain', name: 'n.txt', size: 5, tokens: 2 }
      const { coreHttp } = show({
        open: {
          transcript: transcript({
            seq: 3,
            items: [{ ...input(2, 'hi'), attachments: [file] }, answer(3, 'old answer')],
            runs: [run()]
          })
        }
      })

      fireEvent.click(await screen.findByRole('button', { name: 'Edit message' }))
      fireEvent.click(screen.getByRole('button', { name: 'Send' }))
      await waitFor(() =>
        expect(runPosts(coreHttp)).toContainEqual({
          requestId: expect.any(String),
          chatId: 'c1',
          text: 'hi',
          replaceFrom: 'r1',
          attachments: ['a1']
        })
      )
    })

    it('Rewind posts the run at once and puts its text in the message box, replacing the draft', async () => {
      const { coreHttp } = show({ open: { transcript: done() } })
      coreHttp.respond('POST', '/api/chats/c1/rewind', () => ({ status: 200, body: { seq: 4, text: 'hi' } }))
      fireEvent.change(message(), { target: { value: 'half typed' } })

      fireEvent.click(await screen.findByRole('button', { name: 'Rewind message' }))

      await waitFor(() =>
        expect(coreWrites(coreHttp)).toContainEqual({
          method: 'POST',
          path: '/api/chats/c1/rewind',
          body: { runId: 'r1' }
        })
      )
      await waitFor(() => expect(message()).toHaveValue('hi'))
      expect(message()).toHaveFocus()
    })

    it('Rewind of a quoted message puts its text and quote back in the box', async () => {
      const { coreHttp } = show({ open: { transcript: done() } })
      coreHttp.respond('POST', '/api/chats/c1/rewind', () => ({
        status: 200,
        body: { seq: 4, text: 'hi', quotes: [{ text: 'q' }] }
      }))

      fireEvent.click(await screen.findByRole('button', { name: 'Rewind message' }))

      await waitFor(() => expect(message()).toHaveValue('hi'))
      expect(screen.getByRole('group', { name: 'Quote' })).toHaveTextContent('q')
    })

    it('Rewind of a message with files puts them back as chips', async () => {
      const { coreHttp } = show({ open: { transcript: done() } })
      coreHttp.respond('POST', '/api/chats/c1/rewind', () => ({
        status: 200,
        body: {
          seq: 4,
          text: 'hi',
          attachments: [
            { id: 'a1', kind: 'text', mime: 'text/plain', name: 'notes.txt', size: 2048, tokens: 512 }
          ]
        }
      }))

      fireEvent.click(await screen.findByRole('button', { name: 'Rewind message' }))

      const list = await screen.findByRole('list', { name: 'Attached files' })
      expect(within(list).getByText('notes.txt')).toBeInTheDocument()
    })

    it('a refused rewind is logged and leaves the box as it was', async () => {
      const { coreHttp } = show({ open: { transcript: done() } })
      coreHttp.respond('POST', '/api/chats/c1/rewind', () => ({
        status: 409,
        body: { error: 'chat_busy', message: 'the chat is answering; stop it first' }
      }))
      const logged = vi.spyOn(console, 'error').mockImplementation(() => undefined)
      fireEvent.change(message(), { target: { value: 'half typed' } })

      fireEvent.click(await screen.findByRole('button', { name: 'Rewind message' }))

      await waitFor(() => expect(logged).toHaveBeenCalledWith('Could not rewind the chat', expect.anything()))
      expect(message()).toHaveValue('half typed')
    })

    it('Branch posts the answer seq and opens the new chat, so Back returns', async () => {
      const { coreHttp, store } = show({ open: { transcript: done() } })
      coreHttp.respond('POST', '/api/chats/c1/branch', () => ({ status: 201, body: { chatId: 'c2' } }))

      fireEvent.click(await screen.findByRole('button', { name: 'Branch from here' }))

      await waitFor(() => expect(selectRoute(store.getState())).toEqual({ tab: 'chat', chatId: 'c2' }))
      expect(coreWrites(coreHttp)).toContainEqual({
        method: 'POST',
        path: '/api/chats/c1/branch',
        body: { seq: 3 }
      })
      expect(selectCanGoBack(store.getState())).toBe(true)
    })

    it('a refused branch is logged and leaves the route on the chat', async () => {
      const { coreHttp, store } = show({ open: { transcript: done() } })
      coreHttp.respond('POST', '/api/chats/c1/branch', () => ({
        status: 400,
        body: { error: 'bad_request', message: 'not an answer' }
      }))
      const logged = vi.spyOn(console, 'error').mockImplementation(() => undefined)

      fireEvent.click(await screen.findByRole('button', { name: 'Branch from here' }))

      await waitFor(() => expect(logged).toHaveBeenCalledWith('Could not branch the chat', expect.anything()))
      expect(selectRoute(store.getState())).toEqual({ tab: 'chat', chatId: 'c1' })
    })

    it('swaps the old turn for the new one as the events arrive', async () => {
      const { push } = show({ open: { transcript: done() } })
      expect(await within(conversation()).findByText('old answer')).toBeInTheDocument()

      await push(
        event('turn.retracted', 4, { runId: 'r1' }, 'chat:c1'),
        event('run.queued', 5, { chatId: 'c1', profile: 'chat', model: 'tiny' }, 'run:r2'),
        event('input.received', 6, { chatId: 'c1', requestId: 'x', text: 'hi' }, 'run:r2'),
        event(
          'message.completed',
          7,
          { chatId: 'c1', parts: [{ kind: 'text', text: 'new answer' }], stats, partial: false },
          'run:r2'
        ),
        event('run.finished', 8, { chatId: 'c1', state: 'done' }, 'run:r2')
      )

      expect(await within(conversation()).findByText('new answer')).toBeInTheDocument()
      expect(within(conversation()).queryByText('old answer')).toBeNull()
    })
  })

  describe('quoting a selection', () => {
    const rect = { top: 100, bottom: 120, left: 10, right: 50, width: 40, height: 20, x: 10, y: 100 }

    beforeEach(() => {
      // jsdom has no layout: a fixed rectangle for every range.
      Object.defineProperty(Range.prototype, 'getClientRects', {
        value: () => [rect],
        configurable: true
      })
      Object.defineProperty(Range.prototype, 'getBoundingClientRect', {
        value: () => rect,
        configurable: true
      })
    })

    afterEach(() => {
      document.getSelection()?.removeAllRanges()
    })

    const select = (node: Node, start: number, end: number): void => {
      const range = document.createRange()
      range.setStart(node, start)
      range.setEnd(node, end)
      const selection = document.getSelection()
      selection?.removeAllRanges()
      selection?.addRange(range)
      fireEvent(document, new Event('selectionchange'))
    }
    const textOf = (element: HTMLElement): Text => element.firstChild as Text
    const answered = (text: string, extra: Partial<TranscriptItem> = {}): Transcript =>
      transcript({
        seq: 2,
        items: [input(1, 'first'), { ...answer(2, text), ...extra }],
        runs: [run()]
      })

    const replyBox = (): HTMLElement => screen.getByRole('textbox', { name: 'Reply to this quote' })

    async function openCard(): Promise<void> {
      show({ open: { transcript: answered('Some answer words') } })
      const words = await screen.findByText('Some answer words')
      select(textOf(words), 5, 11)
      fireEvent.click(await screen.findByRole('button', { name: 'Quote' }))
    }

    it("selecting an answer's words shows Quote, and clicking it opens a reply card with the box focused", async () => {
      await openCard()

      expect(screen.getByRole('dialog', { name: 'Reply to quote' })).toBeInTheDocument()
      expect(replyBox()).toHaveFocus()
      expect(screen.queryByRole('button', { name: 'Quote' })).toBeNull()
      expect(screen.queryByRole('group', { name: 'Quote' })).toBeNull()
    })

    it('the reply card shows the quoted text', async () => {
      await openCard()

      expect(within(screen.getByRole('dialog', { name: 'Reply to quote' })).getByText('answer')).toBeVisible()
    })

    it('Add quote shows only once a reply is typed, and adds it', async () => {
      await openCard()
      expect(screen.queryByRole('button', { name: 'Add quote (Enter)' })).toBeNull()

      fireEvent.change(replyBox(), { target: { value: 'Explain this' } })
      expect(screen.getByRole('button', { name: 'Add quote (Enter)' })).not.toHaveAttribute('title')
      fireEvent.click(screen.getByRole('button', { name: 'Add quote (Enter)' }))

      expect(
        within(screen.getByRole('group', { name: 'Quote' })).getByTitle(/Explain this/)
      ).toBeInTheDocument()
      expect(screen.queryByRole('dialog', { name: 'Reply to quote' })).toBeNull()
    })

    it('Enter adds the quote with its reply as a card', async () => {
      await openCard()

      fireEvent.change(replyBox(), { target: { value: '  Explain this ' } })
      fireEvent.keyDown(replyBox(), { key: 'Enter' })

      const card = screen.getByRole('group', { name: 'Quote' })
      expect(card).toHaveTextContent('answer')
      expect(within(card).getByTitle(/Explain this/)).toBeInTheDocument()
      expect(screen.queryByRole('dialog', { name: 'Reply to quote' })).toBeNull()
      expect(message()).toHaveFocus()
    })

    it('Enter in a blank card adds the quote without a reply', async () => {
      await openCard()

      fireEvent.keyDown(replyBox(), { key: 'Enter' })

      expect(screen.getByRole('group', { name: 'Quote' })).not.toHaveTextContent('With reply')
      expect(screen.queryByRole('dialog', { name: 'Reply to quote' })).toBeNull()
    })

    it('Esc and a click outside close the card and add nothing', async () => {
      await openCard()
      fireEvent.keyDown(replyBox(), { key: 'Escape' })
      expect(screen.queryByRole('dialog', { name: 'Reply to quote' })).toBeNull()
      expect(screen.queryByRole('group', { name: 'Quote' })).toBeNull()

      const words = screen.getByText('Some answer words')
      select(textOf(words), 5, 11)
      fireEvent.click(await screen.findByRole('button', { name: 'Quote' }))
      expect(screen.getByRole('dialog', { name: 'Reply to quote' })).toBeInTheDocument()
      fireEvent.pointerDown(message())
      expect(screen.queryByRole('dialog', { name: 'Reply to quote' })).toBeNull()
      expect(screen.queryByRole('group', { name: 'Quote' })).toBeNull()
    })

    it('a reply over 4,000 characters is not added', async () => {
      await openCard()

      fireEvent.change(replyBox(), { target: { value: 'y'.repeat(4001) } })
      fireEvent.keyDown(replyBox(), { key: 'Enter' })

      expect(screen.getByRole('dialog', { name: 'Reply to quote' })).toBeInTheDocument()
      expect(screen.getByText('At most 4,000 characters')).toBeInTheDocument()
      expect(screen.queryByRole('group', { name: 'Quote' })).toBeNull()
    })

    it('selecting thinking or the live answer shows no Quote', async () => {
      const { push } = show({
        open: {
          transcript: answered('Done', {
            parts: [
              { kind: 'reasoning', text: 'pondering deeply' },
              { kind: 'text', text: 'Done' }
            ]
          })
        }
      })
      fireEvent.click(await screen.findByRole('button', { name: /Thought/ }))
      select(textOf(screen.getByText('pondering deeply')), 0, 9)
      expect(screen.queryByRole('button', { name: 'Quote' })).toBeNull()

      await push(
        event('run.queued', 3, { chatId: 'c1', profile: 'chat', model: 'tiny' }),
        event('input.received', 4, { chatId: 'c1', requestId: 'x', text: 'again' }),
        event('run.started', 5, { chatId: 'c1' }),
        event('message.delta', undefined, { text: 'Streaming words', n: 1 })
      )
      const live = await screen.findByText('Streaming words')
      select(textOf(live), 0, 9)
      expect(screen.queryByRole('button', { name: 'Quote' })).toBeNull()
    })

    it('Escape and a scroll of the conversation hide Quote', async () => {
      show({ open: { transcript: answered('Some answer words') } })
      const words = await screen.findByText('Some answer words')

      select(textOf(words), 0, 4)
      expect(await screen.findByRole('button', { name: 'Quote' })).toBeInTheDocument()
      fireEvent.keyDown(document, { key: 'Escape' })
      expect(screen.queryByRole('button', { name: 'Quote' })).toBeNull()

      select(textOf(words), 0, 4)
      expect(await screen.findByRole('button', { name: 'Quote' })).toBeInTheDocument()
      fireEvent.scroll(conversation())
      expect(screen.queryByRole('button', { name: 'Quote' })).toBeNull()
    })

    it('a scroll inside the conversation, such as a collapsed code block, hides Quote', async () => {
      show({ open: { transcript: answered('Some answer words') } })
      const words = await screen.findByText('Some answer words')

      select(textOf(words), 0, 4)
      expect(await screen.findByRole('button', { name: 'Quote' })).toBeInTheDocument()
      fireEvent.scroll(words)
      expect(screen.queryByRole('button', { name: 'Quote' })).toBeNull()
    })

    it('a mouse selection shows Quote only once the button is released', async () => {
      show({ open: { transcript: answered('Some answer words') } })
      const words = await screen.findByText('Some answer words')

      fireEvent.pointerDown(words, { button: 0 })
      select(textOf(words), 5, 11)
      expect(screen.queryByRole('button', { name: 'Quote' })).toBeNull()
      fireEvent.pointerUp(document)
      expect(await screen.findByRole('button', { name: 'Quote' })).toBeInTheDocument()
    })

    it('a selection cleared before the button is released shows no Quote', async () => {
      show({ open: { transcript: answered('Some answer words') } })
      const words = await screen.findByText('Some answer words')

      fireEvent.pointerDown(words, { button: 0 })
      select(textOf(words), 5, 11)
      document.getSelection()?.removeAllRanges()
      fireEvent(document, new Event('selectionchange'))
      fireEvent.pointerUp(document)
      expect(screen.queryByRole('button', { name: 'Quote' })).toBeNull()
    })

    it('a secondary-button press does not hold Quote back', async () => {
      show({ open: { transcript: answered('Some answer words') } })
      const words = await screen.findByText('Some answer words')

      fireEvent.pointerDown(words, { button: 2 })
      select(textOf(words), 5, 11)
      expect(await screen.findByRole('button', { name: 'Quote' })).toBeInTheDocument()
    })

    it('a selection over 4,000 characters shows Quote as aria-disabled with its reason', async () => {
      show({ open: { transcript: answered('x'.repeat(4001)) } })
      const words = await screen.findByText('x'.repeat(4001))

      select(textOf(words), 0, 4001)
      const quote = await screen.findByRole('button', { name: 'Quote' })
      expect(quote).toHaveAttribute('aria-disabled', 'true')
      expect(quote).toHaveAttribute('aria-description', 'Select at most 4,000 characters to quote')
      expect(quote).not.toHaveAttribute('title')
      fireEvent.click(quote)

      expect(screen.queryByRole('group', { name: 'Quote' })).toBeNull()
    })

    it("Quote is centred over the selection's width", async () => {
      show({ open: { transcript: answered('Some answer words') } })
      const words = await screen.findByText('Some answer words')
      // jsdom's zero-sized scroller would clamp the button to its edge: give it room.
      const area = { ...rect, top: 0, bottom: 800, left: 0, right: 1000, width: 1000, height: 800 }
      conversation().getBoundingClientRect = () => area as DOMRect
      const wide = { ...rect, left: 200, right: 300, width: 100 }
      Object.defineProperty(Range.prototype, 'getBoundingClientRect', {
        value: () => wide,
        configurable: true
      })

      select(textOf(words), 0, 4)
      const reply = await screen.findByRole('button', { name: 'Quote' })
      const layerLeft = (reply.parentElement as HTMLElement).getBoundingClientRect().left

      expect(reply.style.left).toBe(`${(wide.left + wide.right) / 2 - layerLeft}px`)
    })
  })
})

describe('ChatScreen find', () => {
  const open = async (): Promise<ReturnType<typeof show>> => {
    const shown = show({
      open: { transcript: transcript({ seq: 2, items: [input(1, 'a question'), answer(2, 'an answer')] }) }
    })
    await within(conversation()).findByText('an answer')
    return shown
  }
  const ctrlF = (target: Element = message()): void => {
    fireEvent.keyDown(target, { key: 'f', ctrlKey: true })
  }
  const findBox = (): HTMLInputElement => screen.getByRole('textbox', { name: 'Find in chat' })

  it('opens on Ctrl+F in the message box with its input focused', async () => {
    await open()
    message().focus()

    ctrlF()

    expect(screen.getByRole('search', { name: 'Find in chat' })).toBeInTheDocument()
    expect(findBox()).toHaveFocus()
  })

  it('focuses and selects the input again on Ctrl+F with the bar open', async () => {
    await open()
    ctrlF()
    fireEvent.change(findBox(), { target: { value: 'answer' } })
    message().focus()

    ctrlF()

    expect(findBox()).toHaveFocus()
    expect([findBox().selectionStart, findBox().selectionEnd]).toEqual([0, 6])
  })

  it('closes on Esc and returns focus to the message box', async () => {
    await open()
    message().focus()
    ctrlF()

    fireEvent.keyDown(findBox(), { key: 'Escape' })

    expect(screen.queryByRole('search')).not.toBeInTheDocument()
    expect(message()).toHaveFocus()
  })

  it('does not open from inside a dialog', async () => {
    await open()
    const dialog = document.createElement('div')
    dialog.setAttribute('role', 'dialog')
    const field = document.createElement('input')
    dialog.append(field)
    document.body.append(dialog)

    ctrlF(field)

    expect(screen.queryByRole('search')).not.toBeInTheDocument()
    dialog.remove()
  })

  it('closes when another chat opens', async () => {
    const { coreHttp, store } = await open()
    ctrlF()
    coreHttp.answer('/api/chats/c2', {
      seq: 0,
      chat: { id: 'c2', title: 'Second chat', titleSource: 'auto', model: 'tiny', updatedAt: 0 }
    })
    coreHttp.answer('/api/chats/c2/messages', transcript({ seq: 1, items: [input(1, 'other question')] }))

    act(() => {
      store.dispatch(navigated({ tab: 'chat', chatId: 'c2' }))
    })

    await within(conversation()).findByText('other question')
    expect(screen.queryByRole('search')).not.toBeInTheDocument()
  })
})

describe('ChatScreen with a long chat', () => {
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

  it('opens another chat, and this one again, at its latest turns', async () => {
    // Eight turns of about 3,000 characters each: the window holds the last three.
    const turns = Array.from({ length: 8 }, (_, index) => index + 1)
    const { coreHttp, store } = show({
      open: {
        transcript: transcript({
          seq: 16,
          items: turns.flatMap((n) => [
            { ...input(n * 2 - 1, `Question ${n}`), runId: `r${n}` },
            { ...answer(n * 2, `Answer ${n} ` + 'word '.repeat(600)), runId: `r${n}` }
          ]),
          runs: turns.map((n) => run({ id: `r${n}`, seq: n * 2 }))
        })
      }
    })
    await within(conversation()).findByText('Question 8')
    expect(screen.queryByText('Question 5')).not.toBeInTheDocument()
    nearTop()
    expect(screen.getByText('Question 3')).toBeInTheDocument()

    coreHttp.answer('/api/chats/c2', {
      seq: 0,
      chat: { id: 'c2', title: 'Second chat', titleSource: 'auto', model: 'tiny', updatedAt: 0 }
    })
    coreHttp.answer('/api/chats/c2/messages', transcript({ seq: 1, items: [input(1, 'other question')] }))
    act(() => {
      store.dispatch(navigated({ tab: 'chat', chatId: 'c2' }))
    })
    await within(conversation()).findByText('other question')
    act(() => {
      store.dispatch(navigated({ tab: 'chat', chatId: 'c1' }))
    })

    await within(conversation()).findByText('Question 8')
    expect(screen.getByText('Question 6')).toBeInTheDocument()
    expect(screen.queryByText('Question 5')).not.toBeInTheDocument()
  })
})

describe('ChatScreen image warning', () => {
  const stored = {
    'chat.attachments:c1': JSON.stringify([
      { id: 'a1', kind: 'image', mime: 'image/png', name: 'shot.png', size: 10, tokens: 100 }
    ])
  }

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['requestAnimationFrame', 'cancelAnimationFrame'] })
  })

  afterEach(() => {
    endFakeFrames()
    vi.restoreAllMocks()
  })

  it('offers the first vision model, and switching sets it on the chat', async () => {
    const { coreHttp } = show({
      open: {},
      storage: stored,
      models: [model('tiny'), model('seer', { vision: true, name: 'Seer' })]
    })
    coreHttp.respond('PATCH', '/api/chats/c1', () => ({ status: 200, body: chatBody() }))

    fireEvent.click(await screen.findByRole('button', { name: 'Switch to Seer' }))

    await waitFor(() =>
      expect(coreWrites(coreHttp)).toContainEqual({
        method: 'PATCH',
        path: '/api/chats/c1',
        body: { model: 'seer' }
      })
    )
  })

  it('without a vision model offers to get one in Settings, on More', async () => {
    const { store } = show({ open: {}, storage: stored })

    fireEvent.click(await screen.findByRole('button', { name: 'Get a vision model…' }))

    const ui = store.getState().ui
    expect(ui.settingsOpen).toBe(true)
    expect(ui.settingsSection).toBe('models')
    expect(ui.modelsTab).toBe('more')
  })

  it('shows no warning when the chat model can see images', async () => {
    show({ open: {}, storage: stored, models: [model('tiny', { vision: true })] })

    await screen.findByRole('button', { name: 'Remove shot.png' })

    expect(screen.queryByText("This model can't see images")).toBeNull()
  })
})
