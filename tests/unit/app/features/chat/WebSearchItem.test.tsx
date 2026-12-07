import { fireEvent, screen, waitFor } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { ChatOptions } from '@app/core/generated'
import { WebSearchItem } from '@app/features/chat/WebSearchItem'
import { DropdownMenu, DropdownMenuContent } from '@app/ui/dropdown-menu'
import { coreWrites } from '../../../fakeCoreHttp'
import { renderWithStore } from '../../../renderWithStore'

const base: ChatOptions = { thinking: false, effort: 'high', preset: 'creative', instructions: 'Be brief' }

interface Setup {
  provider?: 'duckduckgo' | 'brave' | 'google' | 'tavily' | 'searxng'
  keySet?: boolean
  chatId?: string | undefined
  options?: ChatOptions
}

function show(setup: Setup = {}): ReturnType<typeof renderWithStore> {
  const chatId = 'chatId' in setup ? setup.chatId : 'c1'
  const rendered = renderWithStore(
    <DropdownMenu open>
      <DropdownMenuContent>
        <WebSearchItem chatId={chatId} />
      </DropdownMenuContent>
    </DropdownMenu>
  )
  rendered.coreHttp.setConfig('search', {
    rev: 2,
    value: {
      provider: setup.provider ?? 'duckduckgo',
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

const item = (): Promise<HTMLElement> => screen.findByRole('menuitemcheckbox', { name: 'Web search' })

const patches = (http: ReturnType<typeof renderWithStore>['coreHttp']): unknown[] =>
  coreWrites(http)
    .filter((write) => write.method === 'PATCH')
    .map((write) => write.body)

describe('WebSearchItem', () => {
  it('is unavailable for Brave without a key: nothing is written and the note says where to set it up', async () => {
    const { coreHttp } = show({ provider: 'brave', keySet: false })
    const row = await item()

    await waitFor(() => expect(row).toHaveAccessibleDescription('Set up web search in Settings › Chat.'))
    expect(row).toHaveAttribute('aria-disabled', 'true')
    expect(row).toHaveAttribute('aria-checked', 'false')
    fireEvent.click(row)
    expect(coreWrites(coreHttp)).toEqual([])
  })

  it.each([
    ['DuckDuckGo', { provider: 'duckduckgo' } as const],
    ['Brave with a key', { provider: 'brave', keySet: true } as const],
    ['SearXNG', { provider: 'searxng' } as const]
  ])('is available with %s, with no note under it', async (_, setup) => {
    const { coreHttp } = show(setup)
    await waitFor(() => expect(coreHttp.requests.some((r) => r.url.endsWith('/api/search'))).toBe(true))
    const row = await item()

    await waitFor(() => expect(row).not.toHaveAttribute('aria-disabled'))
    expect(row).not.toHaveAccessibleDescription()
  })

  it('turns search on for a saved chat, keeping the other options', async () => {
    const { coreHttp } = show()
    await waitFor(() => expect(coreHttp.requests.some((r) => r.url.endsWith('/api/chats/c1'))).toBe(true))
    const row = await item()
    await waitFor(() => expect(row).not.toHaveAttribute('aria-disabled'))
    fireEvent.click(row)

    await waitFor(() => expect(patches(coreHttp)).toEqual([{ options: { ...base, search: true } }]))
  })

  it('shows a chat with search on as checked and turns it off', async () => {
    const { coreHttp } = show({ options: { ...base, search: true } })
    const row = await item()
    await waitFor(() => expect(row).toHaveAttribute('aria-checked', 'true'))
    fireEvent.click(row)

    await waitFor(() => expect(patches(coreHttp)).toEqual([{ options: { ...base, search: false } }]))
  })

  it('starts a new chat with search on and keeps turning it off in storage, sending nothing', async () => {
    const { coreHttp, platform } = show({ chatId: undefined })
    const row = await item()
    await waitFor(() => expect(row).toHaveAttribute('aria-checked', 'true'))
    fireEvent.click(row)

    await waitFor(() =>
      expect(JSON.parse(platform.storage.values.get('chat.options:new') ?? 'null')).toMatchObject({
        search: false
      })
    )
    expect(coreWrites(coreHttp)).toEqual([])
  })
})
