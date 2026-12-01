import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { act } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import type { ChatItem } from '@app/core/generated'
import { routePath } from '@app/store/route'
import type { ModelInfo } from '@app/core/types'
import { Shell } from '@app/shell/Shell'
import { selectRoute } from '@app/store/uiSlice'
import { renderWithStore } from '../../renderWithStore'

const model = (id: string): ModelInfo => ({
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
  memory: null
})

function show(saved: Parameters<typeof renderWithStore>[1] = {}): ReturnType<typeof renderWithStore> {
  // A chat model, so the Chat tab shows the composer rather than the welcome card.
  return renderWithStore(<Shell />, saved, { models: [model('tiny')] })
}

const press = (key: string, init: KeyboardEventInit = { ctrlKey: true }): boolean =>
  fireEvent.keyDown(document.activeElement ?? window, { key, ...init })
const message = (): HTMLElement => screen.getByRole('textbox', { name: 'Message' })
const palette = (): HTMLElement => screen.getByRole('dialog', { name: 'Command palette' })
const search = (): HTMLElement => screen.getByRole('combobox', { name: 'Search commands' })
const optionNames = (): string[] =>
  within(palette())
    .queryAllByRole('option')
    .map((option) => option.textContent ?? '')
const type = (text: string): void => {
  fireEvent.change(search(), { target: { value: text } })
}

async function openFromComposer(): Promise<void> {
  const field = await screen.findByRole('textbox', { name: 'Message' })
  field.focus()
  press('k')
  await screen.findByRole('dialog', { name: 'Command palette' })
}

describe('CommandPalette', () => {
  it('opens from the message box with Actions and Settings groups, in that order', async () => {
    show()
    await openFromComposer()

    const groups = within(palette())
      .getAllByRole('group')
      .map((group) => group.getAttribute('aria-labelledby'))
      .map((id) => document.getElementById(id ?? '')?.textContent)
    expect(groups).toEqual(['Actions', 'Settings'])
  })

  it('shows each row with its shortcut', async () => {
    show()
    await openFromComposer()

    expect(within(palette()).getByRole('option', { name: /^New chat/ })).toHaveTextContent('Ctrl+N')
    expect(within(palette()).getByRole('option', { name: /^Settings: General/ })).toHaveTextContent('Ctrl+,')
  })

  it('filters by label and says when nothing matches', async () => {
    show()
    await openFromComposer()

    type('dark')
    await waitFor(() => expect(optionNames()).toEqual(['Theme: Dark']))

    type('zzz')
    await waitFor(() => expect(optionNames()).toEqual([]))
    expect(within(palette()).getByText('No results')).toBeInTheDocument()
  })

  it('runs the first match on Enter', async () => {
    const { store } = show({ lastRoute: 'code' })
    await screen.findByRole('button', { name: 'Chat' })
    press('k')
    await screen.findByRole('dialog', { name: 'Command palette' })

    type('new')
    await waitFor(() => expect(optionNames()).toHaveLength(1))
    fireEvent.keyDown(search(), { key: 'Enter' })

    await waitFor(() => expect(selectRoute(store.getState())).toEqual({ tab: 'chat' }))
    expect(screen.queryByRole('dialog', { name: 'Command palette' })).not.toBeInTheDocument()
  })

  it('opens Settings on a section and saves a theme', async () => {
    const { saveSettings } = show()
    await openFromComposer()

    fireEvent.click(within(palette()).getByRole('option', { name: /^Settings: Chat/ }))
    const settings = await screen.findByRole('dialog', { name: 'Settings' })
    expect(within(settings).getByRole('heading', { name: 'Chat' })).toBeInTheDocument()

    fireEvent.keyDown(settings, { key: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Settings' })).not.toBeInTheDocument())
    press('k')
    await screen.findByRole('dialog', { name: 'Command palette' })
    fireEvent.click(within(palette()).getByRole('option', { name: /^Theme: Dark/ }))

    await waitFor(() => expect(saveSettings).toHaveBeenCalledWith({ theme: 'dark' }))
  })

  it('marks the saved theme as current', async () => {
    show({ theme: 'light' })
    await openFromComposer()

    expect(within(palette()).getByRole('option', { name: /^Theme: Light/ })).toHaveTextContent('Current')
    expect(within(palette()).getByRole('option', { name: /^Theme: Dark/ })).not.toHaveTextContent('Current')
  })

  it('closes on Esc with focus back in the message box, and on a second Ctrl+K', async () => {
    show()
    await openFromComposer()

    fireEvent.keyDown(search(), { key: 'Escape' })
    await waitFor(() =>
      expect(screen.queryByRole('dialog', { name: 'Command palette' })).not.toBeInTheDocument()
    )
    expect(message()).toHaveFocus()

    press('k')
    await screen.findByRole('dialog', { name: 'Command palette' })
    press('k')
    await waitFor(() =>
      expect(screen.queryByRole('dialog', { name: 'Command palette' })).not.toBeInTheDocument()
    )
  })

  it('does not open over the Settings dialog', async () => {
    show()
    fireEvent.click(await screen.findByRole('button', { name: 'Settings' }))
    const settings = await screen.findByRole('dialog', { name: 'Settings' })

    fireEvent.keyDown(settings, { key: 'k', ctrlKey: true })

    expect(screen.queryByRole('dialog', { name: 'Command palette' })).not.toBeInTheDocument()
  })
})

describe('CommandPalette chats', () => {
  const chat = (id: string, title: string): ChatItem => ({
    id,
    title,
    titleSource: 'auto',
    model: 'tiny',
    updatedAt: 0,
    activeRun: null
  })

  function showChats(chats: ChatItem[], hits: ChatItem[] = []): ReturnType<typeof renderWithStore> {
    const rendered = show()
    rendered.coreHttp.respond('GET', '/api/chats', (request) => ({
      body: { seq: 1, chats: new URL(request.url).searchParams.has('q') ? hits : chats }
    }))
    return rendered
  }

  const chatRows = (): string[] =>
    within(within(palette()).getByRole('group', { name: 'Chats' }))
      .getAllByRole('option')
      .map((option) => option.textContent ?? '')
  const searches = (rendered: ReturnType<typeof renderWithStore>): string[] =>
    rendered.coreHttp.requests
      .map((request) => new URL(request.url))
      .filter((url) => url.pathname === '/api/chats' && url.searchParams.has('q'))
      .map((url) => url.searchParams.get('q') ?? '')

  it('lists only the 8 newest chats, newest first', async () => {
    const chats = Array.from({ length: 10 }, (_, i) => chat(`c${i + 1}`, `Chat ${i + 1}`))
    showChats(chats)
    await screen.findByRole('textbox', { name: 'Message' })
    press('k')
    await screen.findByRole('dialog', { name: 'Command palette' })

    await waitFor(() => expect(chatRows()).toHaveLength(8))
    expect(chatRows()).toEqual(chats.slice(0, 8).map((item) => item.title))
  })

  it('filters the recent chats by title for one character, without asking core', async () => {
    const rendered = showChats([chat('c1', 'Trip'), chat('c2', 'Pasta'), chat('c3', 'Gym')])
    await screen.findByRole('textbox', { name: 'Message' })
    press('k')
    await screen.findByRole('dialog', { name: 'Command palette' })
    await waitFor(() => expect(chatRows()).toHaveLength(3))

    type('t')

    await waitFor(() => expect(chatRows()).toEqual(['Trip', 'Pasta']))
    expect(searches(rendered)).toEqual([])
  })

  it('asks core once typing pauses and lists a hit whose title lacks the word', async () => {
    const rendered = showChats([chat('c1', 'Trip')], [chat('c9', 'Weekend plans')])
    await screen.findByRole('textbox', { name: 'Message' })
    press('k')
    await screen.findByRole('dialog', { name: 'Command palette' })
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })

    type('zebra')
    act(() => vi.advanceTimersByTime(199))
    expect(searches(rendered)).toEqual([])
    act(() => vi.advanceTimersByTime(1))

    await vi.waitFor(() => expect(chatRows()).toEqual(['Weekend plans']))
    expect(searches(rendered)).toEqual(['zebra'])
    vi.useRealTimers()
  })

  it('opens the highlighted chat on Enter', async () => {
    const { store } = showChats([chat('c1', 'Trip'), chat('c2', 'Pasta')])
    await screen.findByRole('textbox', { name: 'Message' })
    press('k')
    await screen.findByRole('dialog', { name: 'Command palette' })
    await waitFor(() => expect(chatRows()).toHaveLength(2))

    type('pas')
    await waitFor(() => expect(chatRows()).toEqual(['Pasta']))
    fireEvent.keyDown(search(), { key: 'Enter' })

    await waitFor(() => expect(routePath(selectRoute(store.getState()))).toBe('chat/c2'))
  })
})
