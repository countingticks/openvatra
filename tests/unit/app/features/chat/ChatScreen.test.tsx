import { act, fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react'
import { Profiler } from 'react'
import { Provider } from 'react-redux'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  generatedApi,
  type BranchedFrom,
  type ChatBody,
  type Event,
  type MessageStats,
  type ProjectFile,
  type PromptItem,
  type RunSnapshot,
  type Thinking,
  type Transcript,
  type TranscriptItem
} from '@app/core/generated'
import { coreApi } from '@app/core/coreApi'
import type { DownloadItem, ModelInfo } from '@app/core/types'
import { Shell } from '@app/shell/Shell'
import { ChatScreen } from '@app/features/chat'
import { newChatKey, panelToggled, selectChatPanel } from '@app/features/panel'
import { SettingsDialog } from '@app/features/settings'
import { PlatformProvider } from '@app/platform/PlatformProvider'
import { applyMotion } from '@app/ui/motion'
import { useOverPanel } from '@app/ui/overPanel'
import type { Route } from '@app/store/route'
import { navigated, selectCanGoBack, selectRoute, sidebarToggled } from '@app/store/uiSlice'
import { coreWrites } from '../../../fakeCoreHttp'
import { endFakeFrames } from '../../../endFakeFrames'
import { exampleCatalogEntry, renderWithStore } from '../../../renderWithStore'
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
  maxContext: null,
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
    // These tests are about what is shown, not when: a live answer is there at once.
    applyMotion(true)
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

  it('keeps the same message box, focused, through the first send', async () => {
    const { store } = show()
    await screen.findByRole('button', { name: /^Model: tiny,/ })
    const before = message()
    before.focus()

    await type('hi')
    enter()

    await waitFor(() => expect(selectRoute(store.getState())).toEqual({ tab: 'chat', chatId: 'c1' }))
    await waitFor(() => expect(message()).toHaveAttribute('placeholder', 'Reply…'))
    expect(message()).toBe(before)
    expect(message()).toHaveFocus()
  })

  it("a new chat's side panel stays open after its first send", async () => {
    const { store } = show()
    await screen.findByRole('button', { name: /^Model: tiny,/ })
    act(() => void store.dispatch(panelToggled({ chat: newChatKey })))
    const before = selectChatPanel(store.getState(), newChatKey)

    await type('hi')
    enter()

    await waitFor(() => expect(selectRoute(store.getState())).toEqual({ tab: 'chat', chatId: 'c1' }))
    expect(before.open).toBe(true)
    expect(selectChatPanel(store.getState(), 'c1')).toEqual(before)
    // The next new chat starts without one.
    expect(selectChatPanel(store.getState(), newChatKey)).toMatchObject({ open: false, tabs: [] })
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
    await screen.findByRole('button', { name: /^Context: / })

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

    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Install a chat model first.')
    // On the model button's row, so it never pushes the button down.
    expect(alert.parentElement).toContainElement(screen.getByRole('button', { name: /^Model: tiny,/ }))
    expect(await showHint(alert)).toHaveTextContent('Install a chat model first.')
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
    expect(screen.getByPlaceholderText('Ask anything…')).toBeInTheDocument()
  })

  it("shows the chat's title, and a greeting without one", async () => {
    const { store } = show({ open: {} })
    expect(await screen.findByRole('heading', { level: 1, name: 'Quantization formats' })).toBeInTheDocument()

    act(() => {
      store.dispatch(navigated({ tab: 'chat' }))
    })
    // The greeting waits for the chat list, then is the one h1.
    const greeting = await screen.findByRole('heading', { level: 1 })
    expect(screen.getAllByRole('heading', { level: 1 })).toHaveLength(1)
    expect(greeting).not.toHaveTextContent('Quantization formats')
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

  it('lets the last words out before a finished answer gets its actions', async () => {
    applyMotion(false)
    const running = run({ state: 'running' })
    const { push } = show({
      open: {
        transcript: transcript({ seq: 4, items: [input(4, 'hi')], runs: [running], activeRun: running })
      }
    })
    await within(conversation()).findByText('hi')
    await push(event('message.delta', undefined, { text: 'One two ', n: 1 }))
    await waitFor(() => {
      nextFrame()
      expect(conversation()).toHaveTextContent('One')
    })
    const paragraph = within(conversation()).getByText(/One/).closest('p')

    await push(
      event('message.completed', 5, {
        chatId: 'c1',
        parts: [{ kind: 'text', text: 'One two three four' }],
        stats,
        partial: false
      })
    )

    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('Answer finished'))
    expect(screen.queryByRole('button', { name: 'Copy answer' })).toBeNull()
    // The same element: the words on the page don't leave it when the live answer ends.
    expect(paragraph).toBeInTheDocument()

    expect(await screen.findByRole('button', { name: 'Copy answer' })).toBeInTheDocument()
    expect(within(conversation()).getByText('One two three four')).toBeInTheDocument()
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
    conversation().scrollTop = 1600
    fireEvent.scroll(conversation())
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

  describe('dragging Ember', () => {
    // It only moves with animations on.
    beforeEach(() => applyMotion(false))

    /** Picks Ember up and moves it 50 px right; the clock ticks 16 ms every time it is read. */
    async function drag(): Promise<HTMLElement> {
      let now = 0
      vi.spyOn(performance, 'now').mockImplementation(() => (now += 16))
      Element.prototype.setPointerCapture = vi.fn()
      Element.prototype.releasePointerCapture = vi.fn()
      const art = await screen.findByRole('img', { name: 'Ember, idle' })
      const init = { pointerId: 1, button: 0, clientY: 300 }
      fireEvent.pointerDown(art, { ...init, clientX: 100 })
      fireEvent.pointerMove(art, { ...init, clientX: 150 })
      for (let i = 0; i < 8; i++) nextFrame()
      return art
    }

    it('moves Ember on a new chat and lifts it over the title bar (z-20) while it is away', async () => {
      show()

      const art = await drag()

      expect(art.parentElement?.style.transform).toContain('translate(')
      expect(art.parentElement?.parentElement?.parentElement).toHaveClass('z-[21]')
    })

    it('says that Ember may lie over the side panel while it is away, and not after the chat goes', async () => {
      const { unmount } = show()
      const { result } = renderHook(() => useOverPanel())
      expect(result.current).toBe(false)

      await drag()
      expect(result.current).toBe(true)

      act(() => unmount())
      expect(result.current).toBe(false)
    })

    it('does not move Ember in an open chat', async () => {
      show({ open: { transcript: transcript({ seq: 2, items: [], runs: [] }) } })
      await screen.findByRole('heading', { name: 'Quantization formats' })

      const art = await drag()

      expect(art.parentElement?.style.transform).toBe('')
      expect(art.parentElement?.parentElement?.parentElement).toHaveClass('z-[6]')
    })
  })

  describe('Ember at the end of an answer', () => {
    const running = run({ state: 'running' })
    const completed = (seq: number, partial: boolean): Event =>
      event('message.completed', seq, {
        chatId: 'c1',
        model: 'tiny',
        partial,
        parts: [{ kind: 'text', text: 'Hello' }],
        stats
      })
    const answering = (): ReturnType<typeof show> =>
      show({
        open: {
          transcript: transcript({ seq: 2, items: [input(2, 'hi')], runs: [running], activeRun: running })
        }
      })
    const ember = (name: string): Promise<HTMLElement> => screen.findByRole('img', { name: `Ember, ${name}` })

    it('shows loading while the chat’s model loads', async () => {
      show({
        models: [model('tiny', { state: 'loading' })],
        open: {
          transcript: transcript({ seq: 2, items: [input(2, 'hi')], runs: [running], activeRun: running })
        }
      })

      expect(await ember('loading')).toBeInTheDocument()
    })

    it('hops for an answer that finished', async () => {
      const { push } = answering()
      await ember('thinking')

      await push(completed(3, false))
      expect(await ember('success')).toBeInTheDocument()
    })

    it('stays idle after a stopped answer', async () => {
      const { push } = answering()
      await ember('thinking')

      await push(completed(3, true))

      expect(await ember('idle')).toBeInTheDocument()
      expect(screen.queryByRole('img', { name: 'Ember, success' })).not.toBeInTheDocument()
    })

    it('goes straight on to the next message, never hopping in between', async () => {
      const { push } = answering()
      await ember('thinking')

      await push(
        event('input.received', 3, { chatId: 'c1', requestId: 'y', text: 'again' }),
        completed(4, false)
      )

      expect(await ember('thinking')).toBeInTheDocument()
      expect(screen.queryByRole('img', { name: 'Ember, success' })).not.toBeInTheDocument()
    })

    it('shows error after a failure until the message box changes', async () => {
      const { push } = answering()
      await ember('thinking')

      await push(
        event('run.finished', 3, {
          chatId: 'c1',
          state: 'failed',
          error: { code: 'backend_failed', message: 'The model stopped answering.' }
        })
      )
      expect(await ember('error')).toBeInTheDocument()

      fireEvent.input(message(), { target: { value: 'x' } })
      expect(await ember('idle')).toBeInTheDocument()
    })

    it('hops when a failed Ember is clicked, and is fine again; the message box keeps the focus', async () => {
      const { push } = answering()
      await ember('thinking')
      await push(
        event('run.finished', 3, {
          chatId: 'c1',
          state: 'failed',
          error: { code: 'backend_failed', message: 'The model stopped answering.' }
        })
      )
      const failed = await ember('error')
      message().focus()
      expect(message()).toHaveFocus()

      // A prevented mousedown is what stops the browser moving the focus onto Ember.
      expect(fireEvent.mouseDown(failed)).toBe(false)
      fireEvent.click(failed)
      expect(await ember('success')).toBeInTheDocument()
      expect(message()).toHaveFocus()

      // Real time: the hops last two seconds.
      expect(await screen.findByRole('img', { name: 'Ember, idle' }, { timeout: 4000 })).toBeInTheDocument()
      expect(message()).toHaveFocus()
    })

    it('shows idle when opening a chat whose last run failed', async () => {
      const failed = run({ state: 'failed', error: { code: 'backend_failed', message: 'x' } })
      show({
        open: { transcript: transcript({ seq: 2, items: [input(2, 'hi')], runs: [failed] }) }
      })

      await screen.findByRole('button', { name: 'Retry' })
      expect(await ember('idle')).toBeInTheDocument()
      expect(screen.queryByRole('img', { name: 'Ember, error' })).not.toBeInTheDocument()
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

  it('opens the custom style from the model popover, and a saved one rides the first send', async () => {
    const { coreHttp } = show()
    await screen.findByRole('button', { name: /^Model: tiny,/ })

    fireEvent.click(screen.getByRole('button', { name: /^Model:/ }))
    const popover = await screen.findByRole('dialog', { name: 'Models service' })
    fireEvent.click(await within(popover).findByRole('button', { name: 'Style: Default' }))
    fireEvent.click(await screen.findByRole('menuitemradio', { name: /Custom/ }))

    const box = await screen.findByRole('dialog', { name: 'Custom style' })
    expect(screen.queryByRole('dialog', { name: 'Models service' })).not.toBeInTheDocument()

    fireEvent.change(within(box).getByRole('slider', { name: 'Temperature' }), { target: { value: '0.4' } })
    fireEvent.click(within(box).getByRole('button', { name: 'Save' }))

    await waitFor(() =>
      expect(screen.queryByRole('dialog', { name: 'Custom style' })).not.toBeInTheDocument()
    )
    await type('hi')
    enter()
    await waitFor(() =>
      expect(runPosts(coreHttp)).toEqual([
        {
          requestId: expect.any(String),
          text: 'hi',
          model: 'tiny',
          options: {
            thinking: true,
            effort: 'medium',
            preset: 'custom',
            instructions: '',
            search: true,
            sampling: { temperature: 0.4 }
          }
        }
      ])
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

    expect(
      await screen.findByRole('button', { name: 'Context: 3,174 of 32,768 tokens used. Show details' })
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

    const answering = run({ state: 'running' })
    const compacting = async (): Promise<ReturnType<typeof show> & { field: HTMLElement }> => {
      const rendered = show({
        open: { transcript: { ...turns(4), runs: [answering], activeRun: answering } }
      })
      const field = await box()
      await rendered.push(event('compaction.started', undefined, { chatId: 'c1' }))
      await screen.findByText('Summarising earlier messages…')
      return { ...rendered, field }
    }

    it('shows the summarising line with Stop after an answer, then "Earlier messages summarised"', async () => {
      const { push, field } = await compacting()

      expect(screen.getByRole('button', { name: 'Stop (Esc)' })).toBeInTheDocument()
      fireEvent.change(field, { target: { value: '/' } })
      const row = await screen.findByRole('option', { name: /compact/ })
      expect(row).toHaveAttribute('aria-disabled', 'true')
      expect(row).toHaveTextContent('Summarising…')

      await push(
        event('compaction.completed', 9, {
          chatId: 'c1',
          summary: 'The questions so far.',
          tokensBefore: 3000,
          tokensAfter: 500,
          firstKeptSeq: 7
        }),
        event('run.finished', 10, { chatId: 'c1', state: 'done' })
      )

      expect(await screen.findByText(/Earlier messages summarised/)).toBeInTheDocument()
      expect(screen.queryByText('Summarising earlier messages…')).not.toBeInTheDocument()
    })

    it('removes the line without a notice when the run is stopped', async () => {
      const { push } = await compacting()

      await push(event('run.finished', 9, { chatId: 'c1', state: 'stopped' }))

      await waitFor(() => expect(screen.queryByText('Summarising earlier messages…')).not.toBeInTheDocument())
      expect(screen.queryByRole('button', { name: 'Stop (Esc)' })).not.toBeInTheDocument()
      expect(screen.queryByText(/Earlier messages summarised/)).not.toBeInTheDocument()
      expect(screen.queryByRole('button', { name: 'Continue' })).not.toBeInTheDocument()
      expect(screen.queryByRole('alert')).not.toBeInTheDocument()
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
      await screen.findByRole('option', { name: /New prompt/ })
      const options = screen.getAllByRole('option')
      expect(options.map((option) => option.textContent)).toEqual([
        expect.stringContaining('compact'),
        expect.stringContaining('branch'),
        expect.stringContaining('New prompt…')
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
    await screen.findByRole('button', { name: /^Context: 20 of / })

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

    expect(await screen.findByRole('button', { name: /^Context: 1,000 of / })).toBeInTheDocument()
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

    it('searches the web for the last answer from the button', async () => {
      const { coreHttp } = show({ open: { transcript: done() } })

      fireEvent.click(await screen.findByRole('button', { name: 'Search the web for this answer' }))
      await waitFor(() =>
        expect(runPosts(coreHttp)).toEqual([
          { requestId: expect.any(String), chatId: 'c1', replace: 'last', search: 'always' }
        ])
      )
    })

    it('offers no web search while the provider misses its key', async () => {
      const { coreHttp, store } = show({ open: { transcript: done() } })
      coreHttp.setConfig('search', { rev: 2, value: { provider: 'brave', searxngUrl: null } })

      expect(await screen.findByRole('button', { name: 'Regenerate answer' })).toBeInTheDocument()
      await waitFor(() =>
        expect(generatedApi.endpoints.getSearch.select()(store.getState()).data?.ready).toBe(false)
      )
      expect(screen.queryByRole('button', { name: 'Search the web for this answer' })).toBeNull()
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
    expect(ui.modelsPage).toEqual({ page: 'more' })
  })

  it('shows no warning when the chat model can see images', async () => {
    show({ open: {}, storage: stored, models: [model('tiny', { vision: true })] })

    await screen.findByRole('button', { name: 'Remove shot.png' })

    expect(screen.queryByText("This model can't see images")).toBeNull()
  })
  it("gives a new chat each model's own effort and style, also once its options were changed", async () => {
    const thinking: Thinking = { mode: 'toggle', efforts: ['low', 'medium', 'high'] }
    const { coreHttp } = show({ models: [model('tiny', { thinking }), model('big', { thinking })] })
    coreHttp.answer('/api/config/chat', {
      rev: 1,
      value: {
        lastModel: 'tiny',
        instructions: '',
        lastOptions: null,
        efforts: { tiny: 'high', big: 'low' },
        styles: { big: { preset: 'creative' } }
      }
    })
    const modelButton = (): HTMLElement => screen.getByRole('button', { name: /^Model:/ })
    await waitFor(() => expect(modelButton()).toHaveAccessibleName(/^Model: tiny, .*High effort/))

    fireEvent.click(modelButton())
    const menu = await screen.findByRole('dialog', { name: 'Models service' })
    fireEvent.click(await within(menu).findByRole('button', { name: 'Effort: High' }))
    fireEvent.click(await screen.findByRole('menuitemradio', { name: 'Medium' }))
    await waitFor(() => expect(modelButton()).toHaveAccessibleName(/^Model: tiny, .*Medium effort/))

    fireEvent.click(within(menu).getByRole('option', { name: 'big' }))
    await waitFor(() => expect(modelButton()).toHaveAccessibleName(/^Model: big, .*Low effort/))
    if (!screen.queryByRole('dialog', { name: 'Models service' })) fireEvent.click(modelButton())
    expect(await screen.findByRole('button', { name: 'Style: Creative' })).toBeInTheDocument()
  })

  it("shows the effort on the model button, following the menu's choices", async () => {
    show({
      models: [model('tiny', { thinking: { mode: 'toggle', efforts: ['low', 'medium', 'high'] } })]
    })
    const modelButton = (): HTMLElement => screen.getByRole('button', { name: /^Model:/ })
    await waitFor(() =>
      expect(modelButton()).toHaveAccessibleName('Model: tiny, not loaded, Medium effort. Change model')
    )

    fireEvent.click(modelButton())
    const menu = await screen.findByRole('dialog', { name: 'Models service' })
    fireEvent.click(await within(menu).findByRole('button', { name: 'Effort: Medium' }))
    fireEvent.click(await screen.findByRole('menuitemradio', { name: 'High' }))
    await waitFor(() =>
      expect(modelButton()).toHaveAccessibleName('Model: tiny, not loaded, High effort. Change model')
    )

    fireEvent.click(within(menu).getByRole('switch', { name: 'Thinking' }))
    await waitFor(() => expect(modelButton()).toHaveAccessibleName('Model: tiny, not loaded. Change model'))
  })
})

describe('ChatScreen sending', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['requestAnimationFrame', 'cancelAnimationFrame'] })
  })

  afterEach(() => {
    endFakeFrames()
    vi.restoreAllMocks()
  })

  describe('sending from a new chat', () => {
    const animate = vi.fn(() => ({ onfinish: null, oncancel: null, finished: Promise.resolve() }))
    const dockSlides = (): unknown[][] =>
      animate.mock.calls.filter((call) => {
        const [frames] = call as unknown as [{ transform?: string }[]]
        return frames[0]?.transform?.startsWith('translateY')
      })

    beforeEach(() => {
      animate.mockClear()
      Object.defineProperty(Element.prototype, 'animate', {
        value: animate,
        configurable: true,
        writable: true
      })
      // The row that holds the message box sits in the middle of a new chat and at the bottom of an open one.
      vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(function (this: Element) {
        const field = this.querySelector('textarea')
        const top = field === null ? 0 : field.getAttribute('placeholder') === 'Ask anything…' ? 235 : 435
        return new DOMRect(0, top, 100, 20)
      })
      applyMotion(false)
    })

    afterEach(() => {
      Reflect.deleteProperty(Element.prototype, 'animate')
    })

    async function sendFirst(): Promise<void> {
      await screen.findByRole('button', { name: /^Model: tiny,/ })
      await type('hi')
      enter()
    }

    it('animates the box from where it was, once', async () => {
      const { store } = show()

      await sendFirst()

      await waitFor(() => expect(selectRoute(store.getState())).toEqual({ tab: 'chat', chatId: 'c1' }))
      await waitFor(() => expect(message()).toHaveAttribute('placeholder', 'Reply…'))
      expect(dockSlides()).toHaveLength(1)
      expect((dockSlides()[0][0] as { transform: string }[])[0].transform).toBe('translateY(-200px)')
    })

    it('does not animate when core refuses the send', async () => {
      const { coreHttp } = show()
      coreHttp.respond('POST', '/api/runs', () => ({
        status: 409,
        body: { error: 'no_chat_model', message: 'Install a chat model first.' }
      }))

      await sendFirst()

      expect(await screen.findByRole('alert')).toHaveTextContent('Install a chat model first.')
      expect(message()).toHaveAttribute('placeholder', 'Ask anything…')
      expect(dockSlides()).toHaveLength(0)
    })

    it('does not animate when a saved chat is opened from a new one', async () => {
      const { store } = show({ open: {} })
      await screen.findByRole('heading', { level: 1, name: 'Quantization formats' })
      act(() => {
        store.dispatch(navigated({ tab: 'chat' }))
      })
      await screen.findByRole('heading', { level: 1 })

      act(() => {
        store.dispatch(navigated({ tab: 'chat', chatId: 'c1' }))
      })

      await waitFor(() => expect(message()).toHaveAttribute('placeholder', 'Reply…'))
      expect(dockSlides()).toHaveLength(0)
    })

    it('does not animate with animations off', async () => {
      applyMotion(true)
      const { store } = show()

      await sendFirst()

      await waitFor(() => expect(selectRoute(store.getState())).toEqual({ tab: 'chat', chatId: 'c1' }))
      await waitFor(() => expect(message()).toHaveAttribute('placeholder', 'Reply…'))
      expect(dockSlides()).toHaveLength(0)
    })
  })

  describe('rising bubbles', () => {
    const rises = (text: string): boolean =>
      (within(conversation()).getByText(text).closest('.flex-col') as HTMLElement).classList.contains(
        'animate-in'
      )
    const earlier = (): Transcript =>
      transcript({ seq: 3, items: [input(1, 'old'), answer(2, 'old answer')], runs: [run()] })

    it('lifts the message sent in an open chat, not the ones before it', async () => {
      const { push } = show({ open: { transcript: earlier() } })
      await within(conversation()).findByText('old answer')

      await type('next')
      enter()
      await waitFor(() => expect(message()).toHaveValue(''))
      await push(event('input.received', 4, { chatId: 'c1', requestId: 'x', text: 'next' }))

      expect(await within(conversation()).findByText('next')).toBeInTheDocument()
      expect(rises('next')).toBe(true)
      expect(rises('old')).toBe(false)
    })

    it('lifts the first message of a new chat', async () => {
      const { store, push } = show()
      await screen.findByRole('button', { name: /^Model: tiny,/ })
      await type('hello')
      enter()
      await waitFor(() => expect(selectRoute(store.getState())).toEqual({ tab: 'chat', chatId: 'c1' }))

      await push(event('input.received', 2, { chatId: 'c1', requestId: 'x', text: 'hello' }))

      expect(await within(conversation()).findByText('hello')).toBeInTheDocument()
      expect(rises('hello')).toBe(true)
    })

    it('stops lifting once the answer is regenerated', async () => {
      const { push } = show({ open: { transcript: earlier() } })
      await within(conversation()).findByText('old answer')
      await type('next')
      enter()
      await waitFor(() => expect(message()).toHaveValue(''))
      await push(
        event('run.queued', 4, { chatId: 'c1', profile: 'chat', model: 'tiny' }, 'run:r2'),
        event('input.received', 5, { chatId: 'c1', requestId: 'x', text: 'next' }, 'run:r2'),
        event(
          'message.completed',
          6,
          { chatId: 'c1', parts: [{ kind: 'text', text: 'new answer' }], stats, partial: false },
          'run:r2'
        ),
        event('run.finished', 7, { chatId: 'c1', state: 'done' }, 'run:r2')
      )
      await within(conversation()).findByText('new answer')
      expect(rises('next')).toBe(true)

      fireEvent.click(await screen.findByRole('button', { name: 'Regenerate answer' }))

      expect(rises('next')).toBe(false)
    })
  })
})

describe('ChatScreen saved prompts', () => {
  const saved = (name: string, overrides: Partial<PromptItem> = {}): PromptItem => ({
    name,
    body: `The ${name} text`,
    description: '',
    persona: false,
    updatedAt: 0,
    ...overrides
  })
  const rows = (): (string | null)[] => screen.queryAllByRole('option').map((option) => option.textContent)
  const listReads = (http: ReturnType<typeof renderWithStore>['coreHttp']): number =>
    http.requests.filter(({ url }) => url.endsWith('/api/prompts')).length

  it('offers a new chat the prompts, without personas and broken files', async () => {
    const { coreHttp } = show()
    coreHttp.answer('/api/prompts', {
      prompts: [
        saved('summary'),
        saved('tutor', { persona: true }),
        saved('broken', { body: '', problem: { message: 'No text', line: 0 } }),
        saved('brief')
      ]
    })
    await waitFor(() => expect(listReads(coreHttp)).toBeGreaterThan(0))

    await type('/')

    await waitFor(() => expect(rows()).toEqual(['/summary', '/brief']))
  })

  it('reads the list again when a "/" is typed', async () => {
    const { coreHttp } = show()
    await type('/')
    await screen.findByRole('option', { name: /New prompt/ })
    coreHttp.answer('/api/prompts', { prompts: [saved('summary')] })

    await type('')
    await type('/')

    await waitFor(() => expect(rows()).toEqual(['/summary']))
  })

  it('"New prompt…" opens the editor with Name focused, and closing Settings gives the box the focus', async () => {
    renderWithStore(
      <>
        <ChatScreen showWelcome={false} />
        <SettingsDialog />
      </>,
      {},
      { models: [model('tiny')] }
    )
    const box = message()
    await waitFor(() => expect(box).toHaveFocus())
    await type('/')
    await screen.findByRole('option', { name: /New prompt/ })

    enter()

    const name = await screen.findByRole('textbox', { name: 'Name' })
    await waitFor(() => expect(name).toHaveFocus())
    expect(screen.getByRole('heading', { name: 'New prompt' })).toBeInTheDocument()

    fireEvent.keyDown(name, { key: 'Escape' })

    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    await waitFor(() => expect(box).toHaveFocus())
    expect(box).toHaveValue('')
  })

  it("leaves the commands as they are when the prompts can't be loaded", async () => {
    const { coreHttp } = show({
      open: { transcript: transcript({ items: [input(1, 'q'), answer(2, 'a')], seq: 2 }) }
    })
    coreHttp.answer('/api/prompts', { error: 'internal', message: 'disk' }, { status: 500 })
    await screen.findByText('q')

    await type('/')
    await waitFor(() => expect(listReads(coreHttp)).toBeGreaterThan(1))

    expect(rows()).toEqual([expect.stringContaining('/compact'), expect.stringContaining('/branch')])
  })
})

describe('ChatScreen with an archived chat', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  const unarchive = (): HTMLElement | null => screen.queryByRole('button', { name: 'Unarchive' })
  const showArchived = (status = 200): ReturnType<typeof show> => {
    const body = chatBody()
    const rendered = show({ open: { chat: { ...body, chat: { ...body.chat, archivedAt: 5 } } } })
    rendered.coreHttp.respond('PATCH', '/api/chats/c1', () =>
      status === 200 ? { body } : { status, body: { error: 'internal', message: 'disk full' } }
    )
    return rendered
  }
  const title = (): Promise<HTMLElement> =>
    screen.findByRole('heading', { level: 1, name: 'Quantization formats' })

  it('says so beside the title and takes the chat out of the archive, the focus going to the box', async () => {
    const { coreHttp, push } = showArchived()
    await title()
    const button = await screen.findByRole('button', { name: 'Unarchive' })
    expect(screen.getByText('Archived')).toBeInTheDocument()
    button.focus()

    fireEvent.click(button)

    await waitFor(() => expect(message()).toHaveFocus())
    expect(coreWrites(coreHttp).filter((write) => write.method === 'PATCH')).toEqual([
      { method: 'PATCH', path: '/api/chats/c1', body: { archived: false } }
    ])

    await push(event('chat.archived', 1, { archived: false }, 'chat:c1'))

    await waitFor(() => expect(unarchive()).not.toBeInTheDocument())
    expect(screen.queryByText('Archived')).not.toBeInTheDocument()
  })

  it('has neither for a chat that is not archived', async () => {
    show({ open: {} })
    await title()

    expect(unarchive()).not.toBeInTheDocument()
    expect(screen.queryByText('Archived')).not.toBeInTheDocument()
  })

  it('keeps the button when core refuses, which is logged', async () => {
    const error = vi.spyOn(console, 'error').mockImplementation(() => {})
    showArchived(500)

    fireEvent.click(await screen.findByRole('button', { name: 'Unarchive' }))

    await waitFor(() => expect(error).toHaveBeenCalledWith('Could not unarchive the chat', expect.anything()))
    expect(unarchive()).toBeInTheDocument()
  })
})

describe('ChatScreen with a temporary chat', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  const temporaryRoute = { tab: 'chat', chatId: 'c1', temporary: true } as const
  const go = (store: ReturnType<typeof show>['store'], route: Route): void => {
    act(() => {
      store.dispatch(navigated(route))
    })
  }
  const deletes = (http: ReturnType<typeof show>['coreHttp']): string[] =>
    coreWrites(http)
      .filter((write) => write.method === 'DELETE')
      .map((write) => write.path)

  /** A new temporary chat, ready to send from. */
  async function showNew(options: Options = {}): Promise<ReturnType<typeof show>> {
    const rendered = show(options)
    rendered.coreHttp.respond('DELETE', '/api/chats/c1', () => ({ status: 204 }))
    go(rendered.store, { tab: 'chat', temporary: true })
    await screen.findByRole('button', { name: /^Model: tiny,/ })
    return rendered
  }

  /** Holds the answer to POST /api/runs until the returned function is called. */
  function holdRuns(): () => void {
    const answered = globalThis.fetch
    let release = (): void => {}
    const opened = new Promise<void>((resolve) => (release = resolve))
    vi.stubGlobal('fetch', (async (input, init) => {
      const response = await answered(input, init)
      if (input instanceof Request && input.method === 'POST' && input.url.endsWith('/api/runs')) await opened
      return response
    }) satisfies typeof fetch)
    return release
  }

  it('makes it with the first message and stays on it', async () => {
    const { coreHttp, store } = await showNew()

    await type('hi')
    enter()

    await waitFor(() => expect(selectRoute(store.getState())).toEqual(temporaryRoute))
    expect(runPosts(coreHttp)).toEqual([
      { requestId: expect.any(String), text: 'hi', model: 'tiny', temporary: true }
    ])
    expect(deletes(coreHttp)).toEqual([])
  })

  it.each<[string, Route]>([
    ['another chat', { tab: 'chat', chatId: 'c2' }],
    ['a new chat', { tab: 'chat' }]
  ])('deletes one that core answers after the user went to %s, and does not open it', async (_name, to) => {
    const { coreHttp, store } = await showNew()
    coreHttp.answer('/api/chats/c2/messages', transcript())
    const release = holdRuns()
    await type('hi')
    enter()
    await waitFor(() => expect(runPosts(coreHttp)).toHaveLength(1))

    go(store, to)
    release()

    await waitFor(() => expect(deletes(coreHttp)).toEqual(['/api/chats/c1']))
    expect(selectRoute(store.getState())).toEqual(to)
  })

  it('deletes one that core answers after the user started another temporary chat', async () => {
    const { coreHttp, store } = await showNew()
    const release = holdRuns()
    await type('first')
    enter()
    await waitFor(() => expect(runPosts(coreHttp)).toHaveLength(1))

    go(store, { tab: 'chat' })
    go(store, { tab: 'chat', temporary: true })
    release()

    await waitFor(() => expect(deletes(coreHttp)).toEqual(['/api/chats/c1']))
    expect(selectRoute(store.getState())).toEqual({ tab: 'chat', temporary: true })
  })

  describe('its message box', () => {
    const attached = (id: string, name: string): object => ({
      id,
      kind: 'text',
      mime: 'text/plain',
      name,
      size: 5,
      tokens: 1
    })
    const drafted = {
      'chat.draft:new': 'half a thought',
      'chat.quotes:new': JSON.stringify([{ text: 'a quoted line' }]),
      'chat.attachments:new': JSON.stringify([attached('a1', 'notes.txt')])
    }
    /** What the platform's storage holds of message boxes. */
    const stored = ({ platform }: ReturnType<typeof show>): Record<string, string> =>
      Object.fromEntries(
        [...platform.storage.values].filter(([key]) => /^chat\.(draft|quotes|attachments):/.test(key))
      )
    const toggle = ({ store }: ReturnType<typeof show>, on: boolean): void => {
      fireEvent.click(screen.getByRole('button', { name: 'Temporary chat', pressed: !on }))
      expect(selectRoute(store.getState())).toEqual(on ? { tab: 'chat', temporary: true } : { tab: 'chat' })
    }
    const attach = (name: string): void => {
      const input = document.querySelector('input[type="file"]')
      fireEvent.change(input as HTMLInputElement, {
        target: { files: [new File(['hello'], name, { type: 'text/plain' })] }
      })
    }
    const uploaded = async (): Promise<void> => {
      await waitFor(() => expect(screen.queryByRole('status', { name: /Uploading/ })).toBeNull())
    }
    /** Answers uploads with the id a2; `gated` ones only once the returned function is called. */
    function answerUploads({ coreHttp }: ReturnType<typeof show>, gated = false): () => void {
      coreHttp.respond('POST', '/api/attachments', () => ({ status: 201, body: attached('a2', 'more.txt') }))
      coreHttp.respond('DELETE', '/api/attachments/a1', () => ({ status: 204 }))
      coreHttp.respond('DELETE', '/api/attachments/a2', () => ({ status: 204 }))
      if (!gated) return () => {}
      const answered = globalThis.fetch
      let release = (): void => {}
      const opened = new Promise<void>((resolve) => (release = resolve))
      vi.stubGlobal('fetch', (async (input, init) => {
        const url = input instanceof Request ? input.url : String(input)
        if (url.endsWith('/api/attachments')) await opened
        return answered(input, init)
      }) satisfies typeof fetch)
      return release
    }

    it('writes no draft, quote or file to storage, before and after the first message', async () => {
      const rendered = await showNew()
      answerUploads(rendered)

      await type('secret plan')
      attach('more.txt')
      await screen.findByText('more.txt')
      await uploaded()
      enter()
      await waitFor(() => expect(selectRoute(rendered.store.getState())).toEqual(temporaryRoute))
      await waitFor(() => expect(message()).toHaveValue(''))
      await type('and another')
      attach('more.txt')
      await screen.findByText('more.txt')
      await uploaded()

      const keys = rendered.platform.storage.set.mock.calls.map(([key]) => key)
      expect(keys.filter((key) => /^chat\.(draft|quotes|attachments):/.test(key))).toEqual([])
      expect(message()).toHaveValue('and another')
    })

    it('takes the draft, quotes and files of a new chat along, and gives them back', async () => {
      const rendered = show({ storage: drafted })
      await screen.findByRole('button', { name: /^Model: tiny,/ })
      const shown = (): void => {
        expect(message()).toHaveValue('half a thought')
        expect(screen.getByText('“a quoted line”')).toBeInTheDocument()
        expect(screen.getByText('notes.txt')).toBeInTheDocument()
      }

      toggle(rendered, true)
      expect(stored(rendered)).toEqual({})
      shown()

      toggle(rendered, false)
      expect(stored(rendered)).toEqual(drafted)
      shown()
      expect(deletes(rendered.coreHttp)).toEqual([])
    })

    it('keeps a file that is still uploading when it is turned on', async () => {
      const rendered = show()
      await screen.findByRole('button', { name: /^Model: tiny,/ })
      const release = answerUploads(rendered, true)
      attach('more.txt')
      await screen.findByText('more.txt')

      toggle(rendered, true)
      release()

      await uploaded()
      expect(screen.getByText('more.txt')).toBeInTheDocument()
      expect(stored(rendered)).toEqual({})
    })

    it('takes only the instructions of the options along, and sends them', async () => {
      const options = { thinking: false, effort: 'high', preset: 'precise', instructions: 'Be brief' }
      const rendered = show({ storage: { 'chat.options:new': JSON.stringify(options) } })
      await screen.findByRole('button', { name: /^Model: tiny,/ })
      const kept = (): unknown =>
        JSON.parse(rendered.platform.storage.values.get('chat.options:new') ?? 'null')

      toggle(rendered, true)
      expect(kept()).toEqual({ ...options, instructions: '' })
      toggle(rendered, false)
      expect(kept()).toEqual(options)

      toggle(rendered, true)
      await type('hi')
      enter()
      await waitFor(() => expect(runPosts(rendered.coreHttp)).toHaveLength(1))
      expect(runPosts(rendered.coreHttp)[0]).toMatchObject({ temporary: true, options })
      await waitFor(() => expect(kept()).toBeNull())
    })

    it('is emptied when the chat is left, and its unsent files are deleted', async () => {
      const rendered = show({ storage: drafted })
      await screen.findByRole('button', { name: /^Model: tiny,/ })
      answerUploads(rendered)
      toggle(rendered, true)

      go(rendered.store, { tab: 'chat' })

      expect(message()).toHaveValue('')
      expect(screen.queryByText('notes.txt')).not.toBeInTheDocument()
      await waitFor(() => expect(deletes(rendered.coreHttp)).toEqual(['/api/attachments/a1']))
      expect(stored(rendered)).toEqual({})
      go(rendered.store, { tab: 'chat', temporary: true })
      expect(message()).toHaveValue('')
      expect(screen.queryByText('“a quoted line”')).not.toBeInTheDocument()
    })

    it('deletes a file whose upload ends after the chat was left', async () => {
      const rendered = await showNew()
      const release = answerUploads(rendered, true)
      attach('more.txt')
      await screen.findByText('more.txt')

      go(rendered.store, { tab: 'chat' })
      release()

      await waitFor(() => expect(deletes(rendered.coreHttp)).toEqual(['/api/attachments/a2']))
      expect(stored(rendered)).toEqual({})
    })

    it("leaves an ordinary new chat's draft alone", async () => {
      const rendered = await showNew({ storage: drafted })
      const release = holdRuns()
      await type('hi')
      enter()
      await waitFor(() => expect(runPosts(rendered.coreHttp)).toHaveLength(1))

      go(rendered.store, { tab: 'chat' })
      expect(message()).toHaveValue('half a thought')
      release()

      await waitFor(() => expect(deletes(rendered.coreHttp)).toEqual(['/api/chats/c1']))
      expect(message()).toHaveValue('half a thought')
      expect(screen.getByText('notes.txt')).toBeInTheDocument()
      expect(stored(rendered)).toEqual(drafted)
    })

    it('moves to storage when the chat is kept', async () => {
      const rendered = await showNew()
      answerUploads(rendered)
      rendered.coreHttp.respond('PATCH', '/api/chats/c1', () => ({ body: chatBody() }))
      await type('hi')
      enter()
      await waitFor(() => expect(selectRoute(rendered.store.getState())).toEqual(temporaryRoute))
      await type('and then')
      attach('more.txt')
      await screen.findByText('more.txt')
      await uploaded()

      await act(async () => {
        await rendered.store.dispatch(
          coreApi.endpoints.updateChat.initiate({ id: 'c1', body: { temporary: false } })
        )
      })

      const files = JSON.stringify([attached('a2', 'more.txt')])
      expect(stored(rendered)).toEqual({ 'chat.draft:c1': 'and then', 'chat.attachments:c1': files })
      expect(message()).toHaveValue('and then')
      expect(screen.getByText('more.txt')).toBeInTheDocument()
      await type('and then more')
      expect(stored(rendered)).toMatchObject({ 'chat.draft:c1': 'and then more' })
    })
  })

  describe('its toggle and its title row', () => {
    const toggle = (): HTMLElement | null => screen.queryByRole('button', { name: 'Temporary chat' })
    const save = (): HTMLElement | null => screen.queryByRole('button', { name: 'Save this chat' })
    const underGreeting = (): HTMLElement | null =>
      screen.queryByText('Temporary chat. Not saved. Deleted when you leave it.')
    const beside = (): HTMLElement | null => screen.queryByText('Not saved. Deleted when you leave it.')
    const heading = (name: string): HTMLElement | null => screen.queryByRole('heading', { level: 1, name })

    /** A temporary chat with a question and an answer. */
    async function showOpen(more: Partial<Transcript> = {}): Promise<ReturnType<typeof show>> {
      const rendered = show()
      rendered.coreHttp.answer('/api/chats/c1', chatBody())
      rendered.coreHttp.answer(
        '/api/chats/c1/messages',
        transcript({ items: [input(1, 'q'), answer(2, 'a')], seq: 2, ...more })
      )
      go(rendered.store, temporaryRoute)
      await screen.findByText('q')
      return rendered
    }
    /** Holds core's answer to Save until the returned function is called. */
    function holdSave(): () => void {
      const answered = globalThis.fetch
      let release = (): void => {}
      const opened = new Promise<void>((resolve) => (release = resolve))
      vi.stubGlobal('fetch', (async (request, init) => {
        const response = await answered(request, init)
        if (request instanceof Request && request.method === 'PATCH') await opened
        return response
      }) satisfies typeof fetch)
      return release
    }

    it('is off on a new chat, with its name as the hint, and says so under the greeting when on', async () => {
      const { store } = show()
      await screen.findByRole('button', { name: /^Model: tiny,/ })
      expect(toggle()).toHaveAttribute('aria-pressed', 'false')
      expect(await showHint(toggle() as HTMLElement)).toHaveTextContent('Temporary chat')
      expect(underGreeting()).not.toBeInTheDocument()

      fireEvent.click(toggle() as HTMLElement)

      expect(toggle()).toHaveAttribute('aria-pressed', 'true')
      expect(underGreeting()).toBeInTheDocument()
      expect(save()).not.toBeInTheDocument()
      expect(selectRoute(store.getState())).toEqual({ tab: 'chat', temporary: true })

      fireEvent.click(toggle() as HTMLElement)

      expect(toggle()).toHaveAttribute('aria-pressed', 'false')
      expect(underGreeting()).not.toBeInTheDocument()
      expect(selectRoute(store.getState())).toEqual({ tab: 'chat' })
    })

    it('cannot be switched while the first message is on its way', async () => {
      const { coreHttp } = await showNew()
      const release = holdRuns()
      await type('hi')
      enter()
      await waitFor(() => expect(runPosts(coreHttp)).toHaveLength(1))

      expect(toggle()).toBeDisabled()

      release()
      await waitFor(() => expect(toggle()).not.toBeInTheDocument())
    })

    it("is not on a project's new chat, nor on a chat with messages", async () => {
      const { coreHttp, store } = show({ open: {} })
      coreHttp.answer('/api/projects', {
        seq: 1,
        projects: [{ id: 'p1', name: 'Taxes', instructions: '', createdAt: 1 }]
      })
      await waitFor(() => expect(heading('Quantization formats')).toBeInTheDocument())
      expect(toggle()).not.toBeInTheDocument()

      go(store, { tab: 'chat', projectId: 'p1', newChat: true })

      await screen.findByRole('button', { name: 'Project Taxes' })
      expect(toggle()).not.toBeInTheDocument()
    })

    it('with messages says "Temporary chat" in place of the title, that it is not saved, and Save', async () => {
      await showOpen()

      expect(heading('Temporary chat')).toBeInTheDocument()
      expect(heading('Quantization formats')).not.toBeInTheDocument()
      expect(beside()).toBeInTheDocument()
      expect(save()).toBeEnabled()
      expect(document.body.textContent).not.toMatch(/never written|erased/i)
    })

    it('Save keeps the chat: its title comes, the notice goes and the box takes the focus', async () => {
      const { coreHttp, store } = await showOpen()
      coreHttp.respond('PATCH', '/api/chats/c1', () => ({ body: chatBody() }))
      const release = holdSave()
      save()?.focus()

      fireEvent.click(save() as HTMLElement)

      await waitFor(() => expect(save()).toBeDisabled())
      release()
      await waitFor(() => expect(heading('Quantization formats')).toBeInTheDocument())
      expect(coreWrites(coreHttp)).toEqual([
        { method: 'PATCH', path: '/api/chats/c1', body: { temporary: false } }
      ])
      expect(save()).not.toBeInTheDocument()
      expect(beside()).not.toBeInTheDocument()
      await waitFor(() => expect(message()).toHaveFocus())
      expect(selectRoute(store.getState())).toEqual({ tab: 'chat', chatId: 'c1' })
    })

    it('says when it could not be saved, and lets the user try again', async () => {
      vi.spyOn(console, 'error').mockImplementation(() => {})
      const { coreHttp } = await showOpen()
      let status = 500
      coreHttp.respond('PATCH', '/api/chats/c1', () =>
        status === 500 ? { status, body: { error: 'internal', message: 'disk full' } } : { body: chatBody() }
      )
      save()?.focus()

      fireEvent.click(save() as HTMLElement)

      expect(await screen.findByRole('alert')).toHaveTextContent("Couldn't save. Try again.")
      expect(beside()).not.toBeInTheDocument()
      expect(heading('Temporary chat')).toBeInTheDocument()
      expect(save()).toBeEnabled()
      expect(save()).toHaveFocus()

      status = 200
      fireEvent.click(save() as HTMLElement)

      await waitFor(() => expect(heading('Quantization formats')).toBeInTheDocument())
      expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    })

    it('Save works while an answer is being written', async () => {
      const running = run({ state: 'running' })
      const { coreHttp } = await showOpen({
        items: [input(1, 'q')],
        seq: 1,
        runs: [running],
        activeRun: running
      })
      coreHttp.respond('PATCH', '/api/chats/c1', () => ({ body: chatBody() }))
      expect(screen.getByRole('button', { name: 'Stop (Esc)' })).toBeInTheDocument()

      fireEvent.click(save() as HTMLElement)

      await waitFor(() => expect(heading('Quantization formats')).toBeInTheDocument())
      expect(screen.getByRole('button', { name: 'Stop (Esc)' })).toBeInTheDocument()
    })

    it('has no Branch on its answers or in the slash menu, until it is kept', async () => {
      const { coreHttp } = await showOpen()
      coreHttp.respond('PATCH', '/api/chats/c1', () => ({ body: chatBody() }))
      const commands = (): (string | null)[] =>
        screen.getAllByRole('option').map((option) => option.textContent)
      await screen.findByRole('button', { name: 'Copy answer' })
      expect(screen.queryByRole('button', { name: 'Branch from here' })).not.toBeInTheDocument()

      await type('/')

      expect(commands()).toContainEqual(expect.stringContaining('/compact'))
      expect(commands()).not.toContainEqual(expect.stringContaining('/branch'))

      fireEvent.click(save() as HTMLElement)

      expect(await screen.findByRole('button', { name: 'Branch from here' })).toBeInTheDocument()
      await waitFor(() => expect(commands()).toContainEqual(expect.stringContaining('/branch')))
    })
  })

  it('opens a new, ordinary chat when core has it no longer', async () => {
    const { coreHttp, store } = show()
    coreHttp.answer(
      '/api/chats/c9/messages',
      { error: 'chat_not_found', message: 'No such chat.' },
      { status: 404 }
    )

    go(store, { tab: 'chat', chatId: 'c9', temporary: true })

    await waitFor(() => expect(selectRoute(store.getState())).toEqual({ tab: 'chat' }))
  })
})

describe('ChatScreen in a project', () => {
  const projects = [
    { id: 'p1', name: 'Taxes', instructions: '', createdAt: 1 },
    { id: 'p2', name: 'Kitchen', instructions: '', createdAt: 1 }
  ]
  const inProject = (projectId: string): ChatBody => {
    const body = chatBody()
    return { ...body, chat: { ...body.chat, projectId } }
  }
  function showIn(options: Options & { lastRoute?: string } = {}): ReturnType<typeof show> {
    const rendered = show(options)
    rendered.coreHttp.answer('/api/projects', { seq: 1, projects })
    if (options.lastRoute !== undefined) {
      const [, , projectId] = options.lastRoute.split('/')
      act(() => {
        rendered.store.dispatch(navigated({ tab: 'chat', projectId, newChat: true }))
      })
    }
    return rendered
  }
  const crumb = (name: string): Promise<HTMLElement> =>
    screen.findByRole('button', { name: `Project ${name}` })
  const anyCrumb = (): HTMLElement | null => screen.queryByRole('button', { name: /^Project / })
  const go = (rendered: ReturnType<typeof show>, projectId?: string): void => {
    act(() => {
      rendered.store.dispatch(
        navigated(projectId ? { tab: 'chat', projectId, newChat: true } : { tab: 'chat' })
      )
    })
  }

  it('sends the project with the first message of a new chat in it, then opens the chat', async () => {
    const rendered = showIn({ lastRoute: 'chat/project/p1/new' })
    await crumb('Taxes')
    await screen.findByRole('button', { name: /^Model: tiny,/ })
    expect(screen.queryByRole('heading', { level: 1, name: 'Quantization formats' })).toBeNull()
    expect(screen.queryByText('/')).not.toBeInTheDocument()

    await type('hi')
    enter()

    await waitFor(() =>
      expect(runPosts(rendered.coreHttp)).toEqual([
        { requestId: expect.any(String), text: 'hi', model: 'tiny', projectId: 'p1' }
      ])
    )
    await waitFor(() => expect(selectRoute(rendered.store.getState())).toEqual({ tab: 'chat', chatId: 'c1' }))
  })

  it('sends no project for a new chat outside one', async () => {
    const { coreHttp } = showIn()
    await screen.findByRole('button', { name: /^Model: tiny,/ })

    await type('hi')
    enter()

    await waitFor(() => expect(runPosts(coreHttp)).toHaveLength(1))
    expect(runPosts(coreHttp)[0]).not.toHaveProperty('projectId')
    expect(anyCrumb()).not.toBeInTheDocument()
  })

  it('keeps the draft and takes the focus from one new chat to another', async () => {
    const rendered = showIn()
    await screen.findByRole('button', { name: /^Model: tiny,/ })
    await type('half a thought')

    message().blur()
    go(rendered, 'p1')

    expect(message()).toHaveValue('half a thought')
    expect(message()).toHaveFocus()
    expect(await crumb('Taxes')).toBeInTheDocument()

    message().blur()
    go(rendered, 'p2')

    expect(message()).toHaveValue('half a thought')
    expect(message()).toHaveFocus()

    message().blur()
    go(rendered)

    expect(message()).toHaveValue('half a thought')
    expect(message()).toHaveFocus()
    expect(anyCrumb()).not.toBeInTheDocument()
  })

  it('leads to a new chat when the project is not in the list', async () => {
    const { store } = showIn({ lastRoute: 'chat/project/gone/new' })

    await waitFor(() => expect(selectRoute(store.getState())).toEqual({ tab: 'chat' }))
    expect(selectCanGoBack(store.getState())).toBe(true)
  })

  it("names a chat's project before its title, and the name opens its page", async () => {
    const { store } = showIn({ open: { chat: inProject('p1') } })

    const button = await crumb('Taxes')
    expect(button).toHaveTextContent('Taxes')
    expect(screen.getByRole('heading', { level: 1, name: 'Quantization formats' })).toBeInTheDocument()
    expect(screen.getByText('/')).toBeInTheDocument()

    fireEvent.click(button)

    expect(selectRoute(store.getState())).toEqual({ tab: 'chat', projectId: 'p1' })
  })

  it('changes the name when the open chat is moved', async () => {
    const { push } = showIn({ open: { chat: inProject('p1') } })
    await crumb('Taxes')

    await push(event('chat.project', 1, { projectId: 'p2' }, 'chat:c1'))

    expect(await crumb('Kitchen')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Project Taxes' })).not.toBeInTheDocument()

    await push(event('chat.project', 2, { projectId: '' }, 'chat:c1'))

    await waitFor(() => expect(anyCrumb()).not.toBeInTheDocument())
  })

  describe("links to the project's files", () => {
    const text = 'The keeper read the notebook.'
    const tower: ProjectFile = {
      id: 'f1',
      name: 'tower.txt',
      kind: 'text',
      mime: 'text/plain',
      size: 5,
      tokens: 2
    }
    const filesPath = '/api/projects/p1/files'
    const list = (...files: ProjectFile[]): object => ({ files, maxFiles: 50, maxTokens: 3_000_000 })
    const linked = (): HTMLElement | null =>
      document.querySelector('[aria-description="Closest passage: tower.txt"]')

    /** A chat with an answer close to tower.txt; `drawn` counts how often React drew something of it. */
    async function showLinked(
      projectId: string | undefined,
      file: ProjectFile = tower
    ): Promise<ReturnType<typeof show> & { drawn: () => number }> {
      let drawn = 0
      const rendered = renderWithStore(
        <Profiler id="chat" onRender={() => drawn++}>
          <ChatScreen showWelcome={false} />
        </Profiler>,
        { lastRoute: 'chat/c1' },
        { models: [model('tiny')] }
      )
      const { coreHttp } = rendered
      const answered = {
        ...answer(2, text),
        links: [{ from: 0, to: text.length, attachmentId: 'f1', at: 0, len: 5, text }]
      }
      coreHttp.answer('/api/projects', { seq: 1, projects })
      coreHttp.answer(filesPath, list(file))
      coreHttp.answer('/api/chats/c1', projectId === undefined ? chatBody() : inProject(projectId))
      coreHttp.answer('/api/chats/c1/messages', transcript({ items: [answered] }))
      const push = async (...events: Event[]): Promise<void> => {
        await waitFor(() => expect(coreHttp.openStreams()).toBeGreaterThan(0))
        act(() => events.forEach((data) => coreHttp.push({ data })))
      }
      expect(await screen.findByText(text)).toBeInTheDocument()
      return { ...rendered, push, drawn: () => drawn }
    }

    it('go when the chat is moved out, and when the file is removed', async () => {
      const { push, store, coreHttp } = await showLinked('p1')
      await waitFor(() => expect(linked()).toHaveTextContent(text))

      coreHttp.answer(filesPath, list())
      act(() => void store.dispatch(coreApi.util.invalidateTags(['projects'])))
      await waitFor(() => expect(linked()).toBeNull())

      coreHttp.answer(filesPath, list(tower))
      act(() => void store.dispatch(coreApi.util.invalidateTags(['projects'])))
      await waitFor(() => expect(linked()).toHaveTextContent(text))

      await push(event('chat.project', 1, { projectId: '' }, 'chat:c1'))
      await waitFor(() => expect(linked()).toBeNull())
      expect(screen.getByText(text)).toBeInTheDocument()
    })

    it('are not asked for in a chat outside a project', async () => {
      const { coreHttp } = await showLinked(undefined)

      expect(linked()).toBeNull()
      expect(coreHttp.requests.filter(({ url }) => url.endsWith('/files'))).toEqual([])
    })

    it("don't draw the chat again while a file is indexed", async () => {
      const { push, store, drawn } = await showLinked('p1', { ...tower, index: { state: 'waiting' } })
      await waitFor(() => expect(linked()).not.toBeNull())
      const files = (): ProjectFile[] | undefined =>
        coreApi.endpoints.listProjectFiles.select({ id: 'p1' })(store.getState()).data?.files
      const before = drawn()

      for (const done of [1, 2, 3]) {
        await push(event('attachment.indexing', undefined, { id: 'f1', done, total: 4 }, 'system'))
        await waitFor(() =>
          expect(files()).toEqual([{ ...tower, index: { state: 'indexing', done, total: 4 } }])
        )
      }
      await push(event('attachment.indexing', undefined, { id: 'f1', done: 4, total: 4 }, 'system'))
      await waitFor(() => expect(files()).toEqual([tower]))
      // The store tells its readers on the next frame.
      await act(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))))

      expect(drawn()).toBe(before)
      expect(linked()).toHaveTextContent(text)
    })
  })
})

describe('ChatScreen with a persona that is gone', () => {
  const file = (name: string, overrides: Partial<PromptItem> = {}): PromptItem => ({
    name,
    body: 'Teach',
    description: '',
    persona: true,
    updatedAt: 0,
    ...overrides
  })
  const options = { thinking: true, effort: 'medium', preset: 'default', instructions: '' } as const
  const chosen = { ...options, persona: 'tutor' }
  type Http = ReturnType<typeof renderWithStore>['coreHttp']
  const listing = (http: Http, prompts: PromptItem[]): void => http.answer('/api/prompts', { prompts })
  const listReads = (http: Http): number =>
    http.requests.filter(({ url }) => url.endsWith('/api/prompts')).length
  const patches = (http: Http): unknown[] =>
    coreWrites(http)
      .filter((write) => write.method === 'PATCH')
      .map((write) => write.body)
  const line = (): HTMLElement | null => screen.queryByText(/^Persona not found/)
  const remove = (): HTMLElement => screen.getByRole('button', { name: 'Remove the persona from this chat' })
  const focusWindow = (): void => {
    act(() => {
      window.dispatchEvent(new Event('focus'))
    })
  }
  const chatWith = (persona: string): ChatBody => {
    const body = chatBody()
    return { ...body, chat: { ...body.chat, options: { ...options, persona } } }
  }

  /** A saved chat (or a new one) that chose "tutor", with this list. */
  function showChosen(prompts: PromptItem[], saved = true): ReturnType<typeof show> {
    const rendered = show(
      saved
        ? { open: { chat: chatWith('tutor') } }
        : { storage: { 'chat.options:new': JSON.stringify(chosen) } }
    )
    listing(rendered.coreHttp, prompts)
    return rendered
  }

  it.each([
    ['deleted', []],
    ['renamed in Explorer', [file('teacher')]],
    ['turned into a prompt', [file('tutor', { persona: false })]],
    ['broken', [file('tutor', { body: '', problem: { message: 'No text', line: 0 } })]]
  ])('says so when it was %s', async (_how, prompts) => {
    showChosen(prompts)

    const text = await screen.findByText('Persona not found: tutor')
    expect(text).toHaveAttribute('role', 'status')
    expect(remove()).toHaveTextContent('Remove')
  })

  it('shows the whole name in a hint', async () => {
    showChosen([])

    showHint(await screen.findByText('Persona not found: tutor'))

    await waitFor(() => expect(screen.getAllByText('Persona not found: tutor')).toHaveLength(2))
  })

  it.each([
    ['the persona is there', 200, { prompts: [file('tutor')] }],
    ["the list can't be loaded", 500, { error: 'internal', message: 'disk' }]
  ])('says nothing while %s', async (_case, status, body) => {
    const { coreHttp } = show({ open: { chat: chatWith('tutor') } })
    coreHttp.answer('/api/prompts', body, { status })
    await screen.findByRole('heading', { level: 1, name: 'Quantization formats' })
    await waitFor(() => expect(listReads(coreHttp)).toBeGreaterThan(0))
    // The answer is in the store before it is asked for again.
    focusWindow()
    await waitFor(() => expect(listReads(coreHttp)).toBeGreaterThan(1))

    expect(line()).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Remove the persona/ })).not.toBeInTheDocument()
  })

  it('keeps what the first read said when a later one fails', async () => {
    const { coreHttp } = showChosen([])
    await screen.findByText('Persona not found: tutor')
    const before = listReads(coreHttp)

    coreHttp.answer('/api/prompts', { error: 'internal', message: 'disk' }, { status: 500 })
    focusWindow()
    await waitFor(() => expect(listReads(coreHttp)).toBeGreaterThan(before))

    expect(line()).toBeInTheDocument()
  })

  it('takes the line away once the file is back', async () => {
    const { coreHttp } = showChosen([])
    await screen.findByText('Persona not found: tutor')

    listing(coreHttp, [file('tutor')])
    focusWindow()

    await waitFor(() => expect(line()).not.toBeInTheDocument())
  })

  it('Remove in a saved chat sends the options without it and gives the box the focus', async () => {
    const { coreHttp } = showChosen([])
    coreHttp.respond('PATCH', '/api/chats/c1', () => ({ status: 200, body: { seq: 1, chat: {} } }))
    await screen.findByText('Persona not found: tutor')
    remove().focus()

    fireEvent.click(remove())

    await waitFor(() => expect(patches(coreHttp)).toEqual([{ options }]))
    await waitFor(() => expect(message()).toHaveFocus())
  })

  it('Remove in a new chat takes it from the draft and gives the box the focus', async () => {
    const { coreHttp, platform } = showChosen([], false)
    await screen.findByText('Persona not found: tutor')
    remove().focus()

    fireEvent.click(remove())

    await waitFor(() => expect(line()).not.toBeInTheDocument())
    await waitFor(() => expect(message()).toHaveFocus())
    expect(platform.storage.values.get('chat.options:new') ?? '').not.toContain('persona')
    expect(coreWrites(coreHttp)).toEqual([])
  })

  it('says a refused Remove in its place, until the next try or another chat', async () => {
    const { coreHttp, store } = showChosen([])
    let refuse = true
    coreHttp.respond('PATCH', '/api/chats/c1', () =>
      refuse
        ? { status: 500, body: { error: 'internal', message: 'disk' } }
        : { status: 200, body: { seq: 1, chat: {} } }
    )
    await screen.findByText('Persona not found: tutor')

    fireEvent.click(remove())

    expect(await screen.findByRole('alert')).toHaveTextContent("Couldn't save. Try again.")
    expect(line()).not.toBeInTheDocument()
    expect(remove()).toBeInTheDocument()

    act(() => {
      store.dispatch(navigated({ tab: 'chat' }))
    })
    await waitFor(() => expect(screen.queryByRole('alert')).not.toBeInTheDocument())
    act(() => {
      store.dispatch(navigated({ tab: 'chat', chatId: 'c1' }))
    })
    await screen.findByText('Persona not found: tutor')
    fireEvent.click(remove())
    await screen.findByRole('alert')
    refuse = false
    fireEvent.click(remove())

    await waitFor(() => expect(screen.queryByRole('alert')).not.toBeInTheDocument())
    expect(patches(coreHttp)).toHaveLength(3)
  })

  it('gives its place to a send error and comes back after it', async () => {
    const { coreHttp } = showChosen([], false)
    coreHttp.respond('POST', '/api/runs', () => ({
      status: 409,
      body: { error: 'no_chat_model', message: 'Install a chat model first.' }
    }))
    await screen.findByText('Persona not found: tutor')

    await type('hi')
    enter()

    expect(await screen.findByRole('alert')).toHaveTextContent('Install a chat model first.')
    expect(line()).not.toBeInTheDocument()

    await type('hi again')

    expect(await screen.findByText('Persona not found: tutor')).toBeInTheDocument()
  })

  it('says nothing after a rename in Settings', async () => {
    const { coreHttp, push } = showChosen([file('tutor')])
    await screen.findByRole('heading', { level: 1, name: 'Quantization formats' })
    await waitFor(() => expect(listReads(coreHttp)).toBeGreaterThan(0))

    listing(coreHttp, [file('teacher')])
    coreHttp.answer('/api/chats/c1', chatWith('teacher'))
    await push(event('chat.options', 4, { ...options, persona: 'teacher' }, 'chat:c1'))
    const before = listReads(coreHttp)
    focusWindow()

    await waitFor(() => expect(listReads(coreHttp)).toBeGreaterThan(before))
    // The menu shows both have arrived: the chat's new name, and the list that holds it.
    fireEvent.click(screen.getByRole('button', { name: /^Model:/ }))
    fireEvent.click(await screen.findByRole('button', { name: 'Persona: teacher' }))
    expect(await screen.findByRole('menuitemradio', { name: 'teacher', checked: true })).toBeInTheDocument()
    expect(line()).not.toBeInTheDocument()
  })
})

describe('a saved chat without an installed model', () => {
  const welcome = "Let's get you a model"
  const download = (bytes: number): DownloadItem => ({
    id: 'qwen3-4b',
    name: 'qwen3-4b.gguf',
    state: 'downloading',
    bytes,
    total: 5 * 1024 ** 3,
    speed: 1024 ** 2
  })
  const saved = transcript({
    seq: 2,
    items: [input(1, 'What is GGUF?'), answer(2, 'A file format.')],
    runs: [run()]
  })

  function open(
    lastRoute = 'chat/c1',
    downloads: DownloadItem[] = []
  ): ReturnType<typeof renderWithStore> & { go(route: Route): void } {
    const rendered = renderWithStore(
      <Shell />,
      { lastRoute },
      {
        models: [],
        setup: {
          catalog: { entries: [exampleCatalogEntry()], diskFreeBytes: null, recommended: 'qwen3-4b' },
          downloads
        }
      }
    )
    rendered.coreHttp.answer('/api/chats', { seq: 0, chats: [chatBody().chat] })
    rendered.coreHttp.answer('/api/chats/c1', chatBody())
    rendered.coreHttp.answer('/api/chats/c1/messages', saved)
    rendered.coreHttp.answer('/api/projects', {
      seq: 0,
      projects: [{ id: 'p1', name: 'Taxes', instructions: '', createdAt: 1 }]
    })
    return {
      ...rendered,
      go: (route) => act(() => void rendered.store.dispatch(navigated(route)))
    }
  }

  const reading = (): Promise<HTMLElement> => screen.findByText('A file format.')
  const welcomePage = (): HTMLElement | null => screen.queryByRole('heading', { name: welcome })

  it('is shown, while a new chat and a project page show the welcome page', async () => {
    const { go } = open()

    expect(await reading()).toBeInTheDocument()
    expect(welcomePage()).toBeNull()

    go({ tab: 'chat' })
    expect(await screen.findByRole('heading', { name: welcome })).toBeInTheDocument()
    go({ tab: 'chat', projectId: 'p1' })
    expect(welcomePage()).toBeInTheDocument()
    go({ tab: 'chat', chatId: 'c1' })
    expect(await reading()).toBeInTheDocument()
    expect(welcomePage()).toBeNull()
  })

  it('leaves the welcome page its download as it is then, and no end of it over the chat', async () => {
    const { go, setup, core } = open('chat', [download(1024 ** 3)])
    const bar = (): HTMLElement => screen.getByRole('progressbar', { name: 'Download progress' })
    await waitFor(() => expect(bar()).toHaveAttribute('aria-valuenow', '20'))

    go({ tab: 'chat', chatId: 'c1' })
    expect(await reading()).toBeInTheDocument()
    setup.emitDownloads([download(4 * 1024 ** 3)])
    go({ tab: 'chat' })
    await waitFor(() => expect(bar()).toHaveAttribute('aria-valuenow', '80'))

    go({ tab: 'chat', chatId: 'c1' })
    await reading()
    core.emitModels([model('tiny')])
    setup.emitDownloads([{ ...download(5 * 1024 ** 3), state: 'done' }])
    await screen.findByRole('button', { name: /^Model: tiny/ })
    expect(welcomePage()).toBeNull()
    expect(screen.getByText('A file format.')).toBeInTheDocument()
  })

  it('says No model, and keeps a message that is sent in its box', async () => {
    const { coreHttp } = open()
    await reading()

    expect(screen.getByRole('button', { name: /^Model: no model/ })).toHaveTextContent('No model')
    fireEvent.change(message(), { target: { value: 'And GGML?' } })
    fireEvent.keyDown(message(), { key: 'Enter' })

    expect(await screen.findByRole('alert')).toHaveTextContent('No chat model is installed.')
    expect(message()).toHaveValue('And GGML?')
    expect(runPosts(coreHttp)).toEqual([])
  })

  it('keeps the answer on Regenerate, and says why', async () => {
    const { coreHttp } = open()

    fireEvent.click(await screen.findByRole('button', { name: 'Regenerate answer' }))

    expect(await screen.findByRole('alert')).toHaveTextContent('No chat model is installed.')
    expect(screen.getByText('A file format.')).toBeInTheDocument()
    expect(runPosts(coreHttp)).toEqual([])
  })

  it('keeps the editor open with its text on Edit, and says why', async () => {
    const { coreHttp } = open()
    fireEvent.click(await screen.findByRole('button', { name: 'Edit message' }))
    const editor = screen.getByRole('textbox', { name: 'Edit message' })
    fireEvent.change(editor, { target: { value: 'What is GGML?' } })

    fireEvent.keyDown(editor, { key: 'Enter' })

    expect(await screen.findByRole('alert')).toHaveTextContent('No chat model is installed.')
    await waitFor(() => expect(editor).toBeEnabled())
    expect(editor).toHaveValue('What is GGML?')
    expect(runPosts(coreHttp)).toEqual([])
  })
})
