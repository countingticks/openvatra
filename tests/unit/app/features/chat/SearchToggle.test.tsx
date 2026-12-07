import { fireEvent, screen, waitFor } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { ChatOptions } from '@app/core/generated'
import { SearchToggle, searchNoteSeenKey } from '@app/features/chat/SearchToggle'
import { coreWrites } from '../../../fakeCoreHttp'
import { renderWithStore } from '../../../renderWithStore'
import { hintShown, showHint } from '../../../showHint'

const base: ChatOptions = { thinking: false, effort: 'high', preset: 'creative', instructions: 'Be brief' }

interface Setup {
  provider?: 'none' | 'duckduckgo' | 'brave' | 'google' | 'tavily' | 'searxng'
  keySet?: boolean
  chatId?: string | undefined
  options?: ChatOptions
  storage?: Record<string, string>
}

function show(setup: Setup = {}): ReturnType<typeof renderWithStore> {
  const chatId = 'chatId' in setup ? setup.chatId : 'c1'
  const rendered = renderWithStore(<SearchToggle chatId={chatId} />, {}, { storage: setup.storage })
  rendered.coreHttp.setConfig('search', {
    rev: 2,
    value: {
      provider: setup.provider ?? 'none',
      searxngUrl: setup.provider === 'searxng' ? 'http://s' : null
    }
  })
  rendered.coreHttp.searchKeySet = setup.keySet ?? false
  rendered.coreHttp.answer('/api/chats/c1', {
    seq: 0,
    chat: {
      id: 'c1',
      title: 'Hello',
      titleSource: 'auto',
      model: 'm',
      updatedAt: 0,
      options: setup.options ?? base
    }
  })
  rendered.coreHttp.respond('PATCH', '/api/chats/c1', () => ({ status: 200, body: { seq: 1, chat: {} } }))
  return rendered
}

const globe = (): Promise<HTMLElement> => screen.findByRole('button', { name: 'Search the web' })

const patches = (http: ReturnType<typeof renderWithStore>['coreHttp']): unknown[] =>
  coreWrites(http)
    .filter((write) => write.method === 'PATCH')
    .map((write) => write.body)

describe('SearchToggle', () => {
  it('is unavailable with provider none: nothing is written and the hint says where to set it up', async () => {
    const { coreHttp } = show({ provider: 'none' })
    const button = await globe()

    expect(button).toHaveAttribute('aria-pressed', 'false')
    expect(button).toHaveAttribute('aria-disabled', 'true')
    expect(await showHint(button)).toHaveTextContent('Set up web search in Settings › Chat')
    fireEvent.click(button)
    expect(coreWrites(coreHttp)).toEqual([])
  })

  it('is unavailable for Brave without a key, and available with one', async () => {
    const first = show({ provider: 'brave', keySet: false })
    expect(await globe()).toHaveAttribute('aria-disabled', 'true')
    first.unmount()

    show({ provider: 'brave', keySet: true })
    await waitFor(async () => expect(await globe()).not.toHaveAttribute('aria-disabled'))
  })

  it('is available with DuckDuckGo, which needs no key', async () => {
    show({ provider: 'duckduckgo' })
    await waitFor(async () => expect(await globe()).not.toHaveAttribute('aria-disabled'))
  })

  it('is unavailable for Tavily without a key', async () => {
    show({ provider: 'tavily', keySet: false })
    expect(await globe()).toHaveAttribute('aria-disabled', 'true')
  })

  it('is available with SearXNG', async () => {
    show({ provider: 'searxng' })
    await waitFor(async () => expect(await globe()).not.toHaveAttribute('aria-disabled'))
    expect(hintShown()).toBeNull()
  })

  it('turns search on for a saved chat, keeping the other options', async () => {
    const { coreHttp } = show({ provider: 'searxng' })
    const button = await globe()
    await waitFor(() => expect(button).not.toHaveAttribute('aria-disabled'))
    await screen.findByRole('button', { name: 'Search the web', pressed: false })
    await waitFor(() => expect(coreHttp.requests.some((r) => r.url.endsWith('/api/chats/c1'))).toBe(true))
    fireEvent.click(button)

    await waitFor(() => expect(patches(coreHttp)).toEqual([{ options: { ...base, search: true } }]))
  })

  it('shows a chat with search on as pressed and turns it off', async () => {
    const { coreHttp } = show({ provider: 'searxng', options: { ...base, search: true } })
    const button = await screen.findByRole('button', { name: 'Search the web', pressed: true })
    fireEvent.click(button)

    await waitFor(() => expect(patches(coreHttp)).toEqual([{ options: { ...base, search: false } }]))
  })

  it('keeps a new chat’s choice in storage and sends nothing', async () => {
    const { coreHttp, platform } = show({ provider: 'searxng', chatId: undefined })
    const button = await globe()
    await waitFor(() => expect(button).not.toHaveAttribute('aria-disabled'))
    fireEvent.click(button)

    await waitFor(() =>
      expect(JSON.parse(platform.storage.values.get('chat.options:new') ?? 'null')).toMatchObject({
        search: true
      })
    )
    expect(coreWrites(coreHttp)).toEqual([])
  })
})

describe('SearchToggle note', () => {
  const brave = 'Your search is sent to Brave, and the top pages are fetched from their sites.'
  const searxng = 'Your search is sent to your SearXNG, and the top pages are fetched from their sites.'

  /** A saved chat with search off, the globe ready to click. */
  async function ready(setup: Setup): Promise<{ http: ReturnType<typeof show>; button: HTMLElement }> {
    const http = show({ chatId: 'c1', ...setup })
    const button = await screen.findByRole('button', { name: 'Search the web', pressed: false })
    await waitFor(() => expect(button).not.toHaveAttribute('aria-disabled'))
    await waitFor(() =>
      expect(http.coreHttp.requests.some((r) => r.url.endsWith('/api/chats/c1'))).toBe(true)
    )
    return { http, button }
  }

  it('shows the Brave sentence on the first turn-on and still writes search: true', async () => {
    const { http, button } = await ready({ provider: 'brave', keySet: true })
    fireEvent.click(button)

    const note = await screen.findByRole('dialog', { name: 'Web search' })
    expect(note).toHaveTextContent(brave)
    await waitFor(() => expect(patches(http.coreHttp)).toEqual([{ options: { ...base, search: true } }]))
  })

  it('closes with OK and stores it, then shows no note when turned off and on again', async () => {
    // A new chat: its options live in storage, so the pressed state follows each click.
    const { platform } = show({ provider: 'brave', keySet: true, chatId: undefined })
    const button = await globe()
    await waitFor(() => expect(button).not.toHaveAttribute('aria-disabled'))
    fireEvent.click(button)
    const note = await screen.findByRole('dialog', { name: 'Web search' })
    await waitFor(() => expect(screen.getByRole('button', { name: 'OK' })).toHaveFocus())
    fireEvent.click(screen.getByRole('button', { name: 'OK' }))

    await waitFor(() => expect(note).not.toBeInTheDocument())
    expect(platform.storage.values.get(searchNoteSeenKey)).toBe('1')
    await waitFor(() => expect(button).toHaveFocus())

    expect(button).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(button)
    await waitFor(() => expect(button).toHaveAttribute('aria-pressed', 'false'))
    fireEvent.click(button)
    await waitFor(() => expect(button).toHaveAttribute('aria-pressed', 'true'))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('stores it on Escape too', async () => {
    const { http, button } = await ready({ provider: 'brave', keySet: true })
    fireEvent.click(button)
    await screen.findByRole('dialog', { name: 'Web search' })
    fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })

    await waitFor(() => expect(http.platform.storage.values.get(searchNoteSeenKey)).toBe('1'))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('shows no note when it was seen before', async () => {
    const { http, button } = await ready({
      provider: 'brave',
      keySet: true,
      storage: { [searchNoteSeenKey]: '1' }
    })
    fireEvent.click(button)

    await waitFor(() => expect(patches(http.coreHttp)).toHaveLength(1))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('names SearXNG for SearXNG', async () => {
    const { button } = await ready({ provider: 'searxng' })
    fireEvent.click(button)

    expect(await screen.findByRole('dialog', { name: 'Web search' })).toHaveTextContent(searxng)
  })
})
