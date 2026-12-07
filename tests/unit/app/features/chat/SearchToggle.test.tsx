import { fireEvent, screen, waitFor } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { ChatOptions } from '@app/core/generated'
import { SearchToggle } from '@app/features/chat/SearchToggle'
import { coreWrites } from '../../../fakeCoreHttp'
import { renderWithStore } from '../../../renderWithStore'
import { hintShown, showHint } from '../../../showHint'

const base: ChatOptions = { thinking: false, effort: 'high', preset: 'creative', instructions: 'Be brief' }

interface Setup {
  provider?: 'none' | 'brave' | 'searxng'
  keySet?: boolean
  chatId?: string | undefined
  options?: ChatOptions
}

function show(setup: Setup = {}): ReturnType<typeof renderWithStore> {
  const chatId = 'chatId' in setup ? setup.chatId : 'c1'
  const rendered = renderWithStore(<SearchToggle chatId={chatId} />)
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
