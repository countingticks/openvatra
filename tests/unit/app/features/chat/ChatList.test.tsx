import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { ChatItem, Event, ProjectItem, Transcript } from '@app/core/generated'
import type { ModelInfo } from '@app/core/types'
import { routePath } from '@app/store/route'
import { sidebarCurrent } from '@app/ui/sidebarStyles'
import { Shell } from '@app/shell/Shell'
import { selectRoute } from '@app/store/uiSlice'
import { coreWrites } from '../../../fakeCoreHttp'
import type { OptionalMember } from '../../../fakePlatform'
import { renderWithStore } from '../../../renderWithStore'
import { showHint } from '../../../showHint'

const chat = (id: string, title: string, overrides: Partial<ChatItem> = {}): ChatItem => ({
  id,
  title,
  titleSource: 'auto',
  model: 'tiny',
  updatedAt: 0,
  activeRun: null,
  ...overrides
})

const tiny: ModelInfo = {
  id: 'tiny',
  state: 'stopped',
  busy: false,
  sizeBytes: 1024 ** 3,
  kind: 'chat',
  context: null,
  maxContext: null,
  moe: false,
  name: 'tiny',
  quant: null,
  tags: [],
  memory: null
}

const transcript: Transcript = {
  seq: 0,
  items: [],
  runs: [],
  activeRun: null,
  context: { used: 0, size: 0, parts: { system: 0, messages: 0, messageCount: 0, search: 0, files: 0 } }
}

const event = (type: string, seq: number, data: object, stream = 'run:r1'): Event =>
  ({ type, stream, seq, v: 1, time: 0, data }) as Event

function show(
  chats: ChatItem[],
  saved: { lastRoute?: string } = {},
  omit: readonly OptionalMember[] = [],
  storage: Record<string, string> = {}
): ReturnType<typeof renderWithStore> {
  // A chat model, so the Chat tab shows the chat rather than the welcome card.
  const rendered = renderWithStore(<Shell />, saved, { models: [tiny], omit, storage })
  rendered.coreHttp.answer('/api/chats', { seq: 1, chats })
  for (const item of chats) {
    rendered.coreHttp.answer(`/api/chats/${item.id}`, { seq: 1, chat: item })
    rendered.coreHttp.answer(`/api/chats/${item.id}/messages`, transcript)
  }
  return rendered
}

const chatList = (): HTMLElement => screen.getByRole('list', { name: 'Chats' })
const rowNames = (): string[] =>
  within(chatList())
    .getAllByRole('button', { name: (_, element) => element.hasAttribute('title') })
    .map((row) => row.getAttribute('title') ?? '')
const row = (title: string): HTMLElement =>
  within(chatList()).getByRole('button', { name: new RegExp(`^${title}`) })

async function push(rendered: ReturnType<typeof renderWithStore>, ...events: Event[]): Promise<void> {
  await waitFor(() => expect(rendered.coreHttp.openStreams()).toBeGreaterThan(0))
  act(() => events.forEach((data) => rendered.coreHttp.push({ data })))
}

describe('ChatList', () => {
  it('lists a branch under its source, and as a top-level row once the source is deleted', async () => {
    const rendered = show([
      chat('c2', 'Trip (branch)', { branchedFrom: { chatId: 'c1', title: 'Trip' } }),
      chat('c1', 'Trip')
    ])
    await screen.findByRole('list', { name: 'Chats' })

    expect(rowNames()).toEqual(['Trip', 'Trip (branch)'])
    const branches = screen.getByRole('list', { name: 'Branches of Trip' })
    expect(within(branches).getByTitle('Trip (branch)')).toBeInTheDocument()

    await push(rendered, event('chat.deleted', 2, { chatId: 'c1' }, 'chat:c1'))

    await waitFor(() => expect(rowNames()).toEqual(['Trip (branch)']))
    expect(screen.queryByRole('list', { name: /^Branches of/ })).not.toBeInTheDocument()
  })

  describe('branch tree', () => {
    const from = (id: string): Partial<ChatItem> => ({ branchedFrom: { chatId: id, title: id } })
    const chain = (n: number): ChatItem[] =>
      Array.from({ length: n }, (_, i) =>
        chat(`c${n - i}`, `Level ${n - i}`, i === n - 1 ? {} : from(`c${n - i - 1}`))
      )
    const toggle = (title: string): HTMLElement =>
      screen.getByRole('button', { name: `Branches of ${title}` })
    const stored = (rendered: ReturnType<typeof renderWithStore>): unknown =>
      rendered.platform.storage.set.mock.calls.at(-1)?.[1]

    it('nests each branch in its own parent list', async () => {
      show(chain(3))
      await screen.findByRole('list', { name: 'Chats' })

      expect(rowNames()).toEqual(['Level 1', 'Level 2', 'Level 3'])
      const first = screen.getByRole('list', { name: 'Branches of Level 1' })
      expect(within(first).getByTitle('Level 2')).toBeInTheDocument()
      const second = within(first).getByRole('list', { name: 'Branches of Level 2' })
      expect(within(second).getByTitle('Level 3')).toBeInTheDocument()
      expect(
        within(screen.getByRole('list', { name: 'Branches of Level 2' })).queryByTitle('Level 1')
      ).toBeNull()
    })

    it('collapses and expands a chat branches from its chevron, remembers it, and leaves the route alone', async () => {
      const rendered = show(chain(2), { lastRoute: 'chat/c1' })
      await screen.findByRole('list', { name: 'Chats' })
      const route = (): string => routePath(selectRoute(rendered.store.getState()))

      fireEvent.click(toggle('Level 1'))
      expect(rowNames()).toEqual(['Level 1'])
      expect(toggle('Level 1')).toHaveAttribute('aria-expanded', 'false')
      expect(stored(rendered)).toBe('["c1"]')
      expect(route()).toBe('chat/c1')

      fireEvent.click(toggle('Level 1'))
      expect(rowNames()).toEqual(['Level 1', 'Level 2'])
      expect(toggle('Level 1')).toHaveAttribute('aria-expanded', 'true')
      expect(stored(rendered)).toBeNull()
      expect(route()).toBe('chat/c1')
    })

    it('applies a stored collapsed id on first render', async () => {
      show(chain(2), {}, [], { 'chat.branches.collapsed': '["c1"]' })
      await screen.findByRole('list', { name: 'Chats' })

      expect(rowNames()).toEqual(['Level 1'])
      expect(toggle('Level 1')).toHaveAttribute('aria-expanded', 'false')
    })

    it('still shows the open branch under a collapsed source', async () => {
      show([...chain(2), chat('c9', 'Other branch', from('c1'))], { lastRoute: 'chat/c2' }, [], {
        'chat.branches.collapsed': '["c1"]'
      })
      await screen.findByRole('list', { name: 'Chats' })

      expect(rowNames()).toEqual(['Level 1', 'Level 2'])
    })

    it('stops indenting after the third level', async () => {
      show(chain(5))
      await screen.findByRole('list', { name: 'Chats' })

      const padding = (title: string): string => row(title).style.paddingLeft
      expect(padding('Level 3')).not.toBe(padding('Level 2'))
      expect(padding('Level 4')).not.toBe(padding('Level 3'))
      expect(padding('Level 5')).toBe(padding('Level 4'))
    })
  })

  it('lists the chats newest first under Chats', async () => {
    show([chat('c2', 'Rust lifetimes, again'), chat('c1', 'Trip to Cluj')])

    expect(screen.getByRole('heading', { level: 2, name: 'Chats' })).toBeInTheDocument()
    await screen.findByRole('list', { name: 'Chats' })
    expect(rowNames()).toEqual(['Rust lifetimes, again', 'Trip to Cluj'])
  })

  it('says so when there are no chats', async () => {
    show([])

    expect(await screen.findByText('No chats yet')).toBeInTheDocument()
  })

  it('opens a chat from its row and marks it current', async () => {
    const { store } = show([chat('c2', 'Rust lifetimes, again'), chat('c1', 'Trip to Cluj')])
    await screen.findByRole('list', { name: 'Chats' })

    fireEvent.click(row('Rust lifetimes, again'))

    expect(routePath(selectRoute(store.getState()))).toBe('chat/c2')
    expect(row('Rust lifetimes, again')).toHaveAttribute('aria-current', 'page')
    expect(row('Trip to Cluj')).not.toHaveAttribute('aria-current')
    sidebarCurrent.split(' ').forEach((name) => expect(row('Rust lifetimes, again')).toHaveClass(name))
    expect(row('Trip to Cluj')).not.toHaveClass('bg-sidebar-accent')
    expect(row('Trip to Cluj')).not.toHaveClass('font-medium')
    expect(
      await screen.findByRole('heading', { level: 1, name: 'Rust lifetimes, again' })
    ).toBeInTheDocument()
  })

  it('opens a new chat from the +', async () => {
    const { store } = show([chat('c1', 'Trip to Cluj')], { lastRoute: 'chat/c1' })
    await screen.findByRole('list', { name: 'Chats' })

    fireEvent.click(screen.getByRole('button', { name: 'New chat' }))

    expect(routePath(selectRoute(store.getState()))).toBe('chat')
    expect(screen.getByPlaceholderText('Ask anything…')).toBeInTheDocument()
  })

  it('hints Search chats and New chat without a native title', async () => {
    show([chat('c1', 'Trip to Cluj')], { lastRoute: 'chat/c1' })
    await screen.findByRole('list', { name: 'Chats' })
    const search = screen.getByRole('button', { name: 'Search chats' })
    const create = screen.getByRole('button', { name: 'New chat' })

    expect(search).not.toHaveAttribute('title')
    expect(create).not.toHaveAttribute('title')
    expect(await showHint(create)).toHaveTextContent('New chat')
  })

  it('says which chat is answering and which was cut off', async () => {
    show([
      chat('c2', 'Rust lifetimes, again', { activeRun: { id: 'r2', state: 'running' } }),
      chat('c1', 'Trip to Cluj', { activeRun: { id: 'r1', state: 'interrupted' } })
    ])
    await screen.findByRole('list', { name: 'Chats' })

    expect(row('Rust lifetimes, again')).toHaveAccessibleName('Rust lifetimes, again answering')
    expect(row('Trip to Cluj')).toHaveAccessibleName('Trip to Cluj cut off')
  })

  it('renames the row and the header on chat.titled, but never an auto title over a user one', async () => {
    const rendered = show([chat('c1', 'Hello')], { lastRoute: 'chat/c1' })
    await screen.findByRole('heading', { level: 1, name: 'Hello' })
    await screen.findByRole('list', { name: 'Chats' })

    await push(rendered, event('chat.titled', 2, { title: 'Trip to Cluj', source: 'user' }, 'chat:c1'))
    expect(await screen.findByRole('heading', { level: 1, name: 'Trip to Cluj' })).toBeInTheDocument()
    expect(rowNames()).toEqual(['Trip to Cluj'])

    await push(
      rendered,
      event('chat.titled', 3, { title: 'Cluj trip plans', source: 'auto' }, 'chat:c1'),
      event('run.queued', 4, { chatId: 'c1', model: 'tiny', origin: 'user', profile: 'chat', requestId: 'q' })
    )
    // The run.queued after it has landed, so the auto title has been seen.
    await waitFor(() => expect(row('Trip to Cluj')).toHaveAccessibleName('Trip to Cluj answering'))
    expect(screen.getByRole('heading', { level: 1, name: 'Trip to Cluj' })).toBeInTheDocument()
    expect(rowNames()).toEqual(['Trip to Cluj'])
  })
})

describe('long groups', () => {
  // All from 1970, so all stand under Older on any day.
  const many = (count: number): ChatItem[] =>
    Array.from({ length: count }, (_, i) => chat(`c${i + 1}`, `Chat ${i + 1}`))
  const titles = (): string[] =>
    within(chatList())
      .getAllByTitle(/^Chat \d+$/)
      .map((element) => element.title)
  const numbered = (from: number, to: number): string[] =>
    Array.from({ length: to - from + 1 }, (_, i) => `Chat ${from + i}`)
  // By text: a role query over hundreds of rows takes seconds.
  const showMore = (): HTMLElement | null => within(chatList()).queryByText('Show more')
  const press = (): void => {
    showMore()!.focus()
    fireEvent.click(showMore()!)
  }
  const focused = (): string | null => document.activeElement!.getAttribute('title')
  // Hundreds of rows with a menu each take longer than a test's usual 5 s on a busy PC.
  const slow = 60_000

  it.each([
    [99, 99, false],
    [100, 100, false],
    [101, 100, true],
    [350, 100, true]
  ])(
    'draws %i trees as %i rows at first',
    async (count, rows, more) => {
      show(many(count))
      await screen.findByRole('list', { name: 'Chats' })

      expect(titles()).toEqual(numbered(1, rows))
      expect(showMore() !== null).toBe(more)
    },
    slow
  )

  it(
    'draws 200 more at each press, with the focus on the first of them, and 100 again after a fold',
    async () => {
      show(many(350))
      await screen.findByRole('list', { name: 'Chats' })

      press()
      expect(titles()).toEqual(numbered(1, 300))
      expect(focused()).toBe('Chat 101')

      press()
      expect(titles()).toEqual(numbered(1, 350))
      expect(focused()).toBe('Chat 301')
      expect(showMore()).toBeNull()

      const older = within(chatList()).getByText('Older')
      fireEvent.click(older)
      fireEvent.click(older)
      expect(titles()).toEqual(numbered(1, 100))
      expect(showMore()).not.toBeNull()
    },
    slow
  )

  it.each([
    [300, 'Chat 101'],
    [101, 'Chat 102']
  ])(
    'draws the open chat when it is number %i, and Show more focuses a row that is new',
    async (open, first) => {
      show(many(350), { lastRoute: `chat/c${open}` })
      await screen.findByRole('list', { name: 'Chats' })

      expect(titles()).toEqual([...numbered(1, 100), `Chat ${open}`])
      press()

      expect(titles()).toEqual(numbered(1, 300))
      expect(focused()).toBe(first)
    },
    slow
  )

  it.each([
    [50, 'Chat 51'],
    [100, 'Chat 99']
  ])(
    'gives the focus of deleted chat number %i to %s',
    async (number, heir) => {
      const rendered = show(many(150))
      rendered.coreHttp.respond('DELETE', `/api/chats/c${number}`, () => ({ status: 204 }))
      await screen.findByRole('list', { name: 'Chats' })
      const trigger = within(chatList()).getByLabelText(`Actions for Chat ${number}`)
      trigger.focus()
      fireEvent.click(trigger)
      fireEvent.click(within(await screen.findByRole('menu')).getByText('Delete'))
      const dialog = await screen.findByRole('dialog', { name: 'Delete chat' })
      fireEvent.click(within(dialog).getByText('Delete', { selector: 'button' }))
      await waitFor(() => expect(screen.queryByText('Delete chat')).toBeNull())

      await push(rendered, event('chat.deleted', 2, { chatId: `c${number}` }, `chat:c${number}`))

      await waitFor(() => expect(focused()).toBe(heir))
    },
    slow
  )
})

describe('date groups', () => {
  const day = 24 * 3_600_000
  const now = new Date(2026, 10, 18, 15, 30).getTime()
  const dated = [
    chat('c3', 'Fresh chat', { updatedAt: now - 3_600_000 }),
    chat('c2', 'Mid week', { updatedAt: now - 3 * day }),
    chat('c1', 'Ancient', { updatedAt: now - 30 * day })
  ]
  const headers = (): string[] =>
    within(chatList())
      .getAllByRole('button', { expanded: true })
      .concat(within(chatList()).queryAllByRole('button', { expanded: false }))
      .filter((button) => !button.getAttribute('aria-label')?.startsWith('Actions for'))
      .map((button) => button.textContent ?? '')
  const header = (label: string): HTMLElement => within(chatList()).getByRole('button', { name: label })

  afterEach(() => {
    vi.useRealTimers()
  })

  function showDated(
    chats: ChatItem[] = dated,
    saved: { lastRoute?: string } = {},
    storage: Record<string, string> = {}
  ): ReturnType<typeof renderWithStore> {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(now)
    return show(chats, saved, [], storage)
  }

  it('lists Today, Previous 7 days and Older in that order, each expanded', async () => {
    showDated()
    await screen.findByRole('list', { name: 'Chats' })

    expect(headers()).toEqual(['Today', 'Previous 7 days', 'Older'])
    for (const label of ['Today', 'Previous 7 days', 'Older']) {
      expect(header(label)).toHaveAttribute('aria-expanded', 'true')
    }
    expect(within(screen.getByRole('list', { name: 'Today' })).getByTitle('Fresh chat')).toBeInTheDocument()
  })

  it('has no header for a group without chats', async () => {
    showDated([dated[0]])
    await screen.findByRole('list', { name: 'Chats' })

    expect(headers()).toEqual(['Today'])
  })

  it('keeps every row under the Chats list for chats of any age', async () => {
    showDated([chat('c1', 'Trip to Cluj')])
    await screen.findByRole('list', { name: 'Chats' })

    expect(within(screen.getByRole('list', { name: 'Older' })).getAllByRole('button')).not.toHaveLength(0)
    expect(rowNames()).toEqual(['Trip to Cluj'])
  })

  it('folds a group, hiding its rows, and remembers it', async () => {
    const rendered = showDated()
    await screen.findByRole('list', { name: 'Chats' })

    fireEvent.click(header('Previous 7 days'))
    expect(header('Previous 7 days')).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByRole('list', { name: 'Previous 7 days' })).not.toBeInTheDocument()
    expect(rowNames()).toEqual(['Fresh chat', 'Ancient'])
    expect(rendered.platform.storage.set).toHaveBeenLastCalledWith('chat.groups.folded', '["week"]')

    fireEvent.click(header('Previous 7 days'))
    expect(header('Previous 7 days')).toHaveAttribute('aria-expanded', 'true')
    expect(rendered.platform.storage.set).toHaveBeenLastCalledWith('chat.groups.folded', null)
  })

  it('still shows the open chat of a folded group, and only that one', async () => {
    const chats = [...dated, chat('c4', 'Also this week', { updatedAt: now - 2 * day })]
    showDated(chats, { lastRoute: 'chat/c2' })
    await screen.findByRole('list', { name: 'Chats' })

    fireEvent.click(header('Previous 7 days'))

    expect(rowNames()).toEqual(['Fresh chat', 'Mid week', 'Ancient'])
  })

  it('shows a folded group only the source and the open branch', async () => {
    const week = (id: string, title: string, days: number, from?: string): ChatItem =>
      chat(id, title, {
        updatedAt: now - days * day,
        ...(from === undefined ? {} : { branchedFrom: { chatId: from, title: 'Plan' } })
      })
    const chats = [
      chat('c0', 'Fresh chat', { updatedAt: now - 3_600_000 }),
      week('c4', 'Plan (branch 2)', 2, 'c1'),
      week('c3', 'Plan (branch)', 3, 'c1'),
      week('c2', 'Other', 4),
      week('c1', 'Plan', 5)
    ]
    showDated(chats, { lastRoute: 'chat/c3' })
    await screen.findByRole('list', { name: 'Chats' })

    fireEvent.click(header('Previous 7 days'))

    expect(rowNames()).toEqual(['Fresh chat', 'Plan', 'Plan (branch)'])
  })

  it.each([
    ['["older"]', ['Fresh chat', 'Mid week'], 'false'],
    ['not json', ['Fresh chat', 'Mid week', 'Ancient'], 'true']
  ])('starts from the stored folds %s', async (stored, names, expanded) => {
    showDated(dated, {}, { 'chat.groups.folded': stored })
    await screen.findByRole('list', { name: 'Chats' })

    expect(header('Older')).toHaveAttribute('aria-expanded', expanded)
    expect(rowNames()).toEqual(names)
  })

  describe('Archived', () => {
    const kept = chat('c9', 'Put away', { updatedAt: now - 3_600_000, archivedAt: now })
    const foldKeys = (rendered: ReturnType<typeof renderWithStore>): unknown[] =>
      rendered.platform.storage.set.mock.calls.filter(([key]) => String(key).startsWith('chat.groups.'))

    it.each<[string, Record<string, string>]>([
      ['"older" folded stored', { 'chat.groups.folded': '["older"]' }],
      ['nothing stored', {}],
      ['an "archived" among the folds', { 'chat.groups.folded': '["archived"]' }]
    ])('starts folded with %s', async (_, storage) => {
      showDated([...dated, kept], {}, storage)
      await screen.findByRole('list', { name: 'Chats' })

      expect(header('Archived')).toHaveAttribute('aria-expanded', 'false')
      expect(rowNames()).not.toContain('Put away')
    })

    it('remembers being opened and folded in its own key', async () => {
      const rendered = showDated([...dated, kept])
      await screen.findByRole('list', { name: 'Chats' })

      fireEvent.click(header('Archived'))
      expect(header('Archived')).toHaveAttribute('aria-expanded', 'true')
      expect(rowNames()).toContain('Put away')
      expect(foldKeys(rendered)).toEqual([['chat.groups.archivedOpen', 'true']])

      fireEvent.click(header('Archived'))
      expect(header('Archived')).toHaveAttribute('aria-expanded', 'false')
      expect(foldKeys(rendered)).toEqual([
        ['chat.groups.archivedOpen', 'true'],
        ['chat.groups.archivedOpen', null]
      ])
    })

    it('starts open when stored so', async () => {
      showDated([...dated, kept], {}, { 'chat.groups.archivedOpen': 'true' })
      await screen.findByRole('list', { name: 'Chats' })

      expect(header('Archived')).toHaveAttribute('aria-expanded', 'true')
      expect(rowNames()).toContain('Put away')
    })

    it('shows the open chat under the folded header', async () => {
      const other = chat('c8', 'Also away', { archivedAt: now })
      showDated([...dated, kept, other], { lastRoute: 'chat/c9' })
      await screen.findByRole('list', { name: 'Chats' })

      expect(header('Archived')).toHaveAttribute('aria-expanded', 'false')
      expect(rowNames()).toContain('Put away')
      expect(rowNames()).not.toContain('Also away')
    })

    it('is the whole list when every chat is archived', async () => {
      showDated([kept])
      await screen.findByRole('list', { name: 'Chats' })

      expect(
        within(chatList())
          .getAllByRole('button')
          .map((button) => button.textContent)
      ).toEqual(['Archived'])
      expect(screen.queryByText('No chats yet')).not.toBeInTheDocument()
    })
  })

  it('shows search hits with no group headers', async () => {
    const rendered = showDated()
    await screen.findByRole('list', { name: 'Chats' })
    rendered.coreHttp.respond('GET', '/api/chats', (request) => ({
      body: {
        seq: 1,
        chats: new URL(request.url).searchParams.has('q') ? [dated[2]] : dated
      }
    }))
    vi.useFakeTimers({ toFake: ['Date', 'setTimeout', 'clearTimeout'] })
    vi.setSystemTime(now)

    fireEvent.click(screen.getByRole('button', { name: 'Search chats' }))
    fireEvent.change(screen.getByRole('textbox', { name: 'Search chats' }), { target: { value: 'anc' } })
    act(() => vi.advanceTimersByTime(200))

    await vi.waitFor(() => expect(rowNames()).toEqual(['Ancient']))
    expect(screen.queryByRole('button', { name: 'Older' })).not.toBeInTheDocument()
  })
})

describe('chat actions', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  async function openActions(title: string): Promise<HTMLElement> {
    fireEvent.click(await screen.findByRole('button', { name: `Actions for ${title}` }))
    return screen.findByRole('menu')
  }

  const itemNames = (menu: HTMLElement): string[] =>
    within(menu)
      .getAllByRole('menuitem')
      .map((item) => item.textContent ?? '')

  async function startRename(title: string): Promise<HTMLInputElement> {
    fireEvent.click(within(await openActions(title)).getByRole('menuitem', { name: 'Rename' }))
    return (await screen.findByRole('textbox', { name: 'Chat title' })) as HTMLInputElement
  }

  const patches = (rendered: ReturnType<typeof renderWithStore>): unknown[] =>
    coreWrites(rendered.coreHttp).filter((write) => write.method === 'PATCH')

  const allItems = ['Pin', 'Rename', 'Branch', 'Move to project', 'Export…', 'Archive', 'Delete']

  it('offers Pin, Rename, Branch, Move to project, Export…, Archive and Delete from … and from a right-click', async () => {
    show([chat('c1', 'Trip to Cluj')])

    expect(itemNames(await openActions('Trip to Cluj'))).toEqual(allItems)
    fireEvent.keyDown(screen.getByRole('menu'), { key: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('menu')).not.toBeInTheDocument())

    fireEvent.contextMenu(row('Trip to Cluj'))
    expect(itemNames(await screen.findByRole('menu'))).toEqual(allItems)
  })

  it.each<[string, Partial<ChatItem>, string[]]>([
    [
      'pinned',
      { pinnedAt: 1 },
      ['Unpin', 'Rename', 'Branch', 'Move to project', 'Export…', 'Archive', 'Delete']
    ],
    ['archived', { archivedAt: 1 }, ['Rename', 'Branch', 'Move to project', 'Export…', 'Unarchive', 'Delete']]
  ])('offers a %s chat its own items', async (_, filed, items) => {
    show([chat('c1', 'Trip to Cluj', filed)], {}, [], { 'chat.groups.archivedOpen': 'true' })

    expect(itemNames(await openActions('Trip to Cluj'))).toEqual(items)
  })

  it('puts one separator right before Delete in both menus', async () => {
    show([chat('c1', 'Trip to Cluj')])
    const beforeDelete = (menu: HTMLElement): void => {
      const separators = within(menu).getAllByRole('separator')
      expect(separators).toHaveLength(1)
      expect(
        separators[0].compareDocumentPosition(within(menu).getByRole('menuitem', { name: 'Delete' }))
      ).toBe(Node.DOCUMENT_POSITION_FOLLOWING)
      expect(itemNames(menu)).toEqual(allItems)
    }

    beforeDelete(await openActions('Trip to Cluj'))
    fireEvent.keyDown(screen.getByRole('menu'), { key: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('menu')).not.toBeInTheDocument())

    fireEvent.contextMenu(row('Trip to Cluj'))
    beforeDelete(await screen.findByRole('menu'))
  })

  it('keeps the separator before Delete on a host without files', async () => {
    show([chat('c1', 'Trip to Cluj')], {}, ['files'])
    const menu = await openActions('Trip to Cluj')

    const separator = within(menu).getByRole('separator')
    expect(separator.compareDocumentPosition(within(menu).getByRole('menuitem', { name: 'Delete' }))).toBe(
      Node.DOCUMENT_POSITION_FOLLOWING
    )
    expect(itemNames(menu)).toEqual(['Pin', 'Rename', 'Branch', 'Move to project', 'Archive', 'Delete'])
  })

  it('renames on Enter with the trimmed text', async () => {
    const rendered = show([chat('c1', 'Trip to Cluj')])
    rendered.coreHttp.respond('PATCH', '/api/chats/c1', () => ({
      body: { seq: 2, chat: chat('c1', 'Cluj in autumn', { titleSource: 'user' }) }
    }))
    const field = await startRename('Trip to Cluj')
    expect(field).toHaveValue('Trip to Cluj')
    await waitFor(() => expect(field).toHaveFocus())

    fireEvent.change(field, { target: { value: '  Cluj in autumn  ' } })
    fireEvent.keyDown(field, { key: 'Enter' })

    await waitFor(() =>
      expect(patches(rendered)).toEqual([
        { method: 'PATCH', path: '/api/chats/c1', body: { title: 'Cluj in autumn' } }
      ])
    )
    expect(row('Cluj in autumn')).toHaveFocus()
  })

  it.each([
    ['Esc', 'Cluj in autumn', 'Escape'],
    ['an empty text', '   ', 'Enter']
  ])('sends nothing on %s', async (_, text, key) => {
    const rendered = show([chat('c1', 'Trip to Cluj')])
    const field = await startRename('Trip to Cluj')

    fireEvent.change(field, { target: { value: text } })
    fireEvent.keyDown(field, { key })

    await waitFor(() => expect(row('Trip to Cluj')).toHaveFocus())
    expect(screen.queryByRole('textbox', { name: 'Chat title' })).not.toBeInTheDocument()
    expect(patches(rendered)).toEqual([])
  })

  it('puts the old title back when the rename fails', async () => {
    const error = vi.spyOn(console, 'error').mockImplementation(() => {})
    const rendered = show([chat('c1', 'Trip to Cluj')])
    rendered.coreHttp.respond('PATCH', '/api/chats/c1', () => ({
      status: 500,
      body: { error: 'internal', message: 'disk full' }
    }))
    const field = await startRename('Trip to Cluj')

    fireEvent.change(field, { target: { value: 'Cluj in autumn' } })
    fireEvent.keyDown(field, { key: 'Enter' })

    await waitFor(() => expect(error).toHaveBeenCalledWith('Could not rename the chat', expect.anything()))
    expect(rowNames()).toEqual(['Trip to Cluj'])
  })

  it('exports through the host', async () => {
    const rendered = show([chat('c1', 'Trip to Cluj')])

    fireEvent.click(within(await openActions('Trip to Cluj')).getByRole('menuitem', { name: 'Export…' }))

    expect(rendered.platform.files.exportChat).toHaveBeenCalledWith('c1')
  })

  it('leaves Export out on a host without files', async () => {
    show([chat('c1', 'Trip to Cluj')], {}, ['files'])

    expect(itemNames(await openActions('Trip to Cluj'))).toEqual([
      'Pin',
      'Rename',
      'Branch',
      'Move to project',
      'Archive',
      'Delete'
    ])
  })

  const filing = (type: string, seq: number, data: object, id = 'c1'): Event =>
    ({ type, stream: `chat:${id}`, seq, v: 1, time: 10, data }) as Event
  const choose = async (title: string, item: string): Promise<void> => {
    fireEvent.click(within(await openActions(title)).getByRole('menuitem', { name: item }))
  }
  const answerPatch = (rendered: ReturnType<typeof renderWithStore>, ...ids: string[]): void =>
    ids.forEach((id) =>
      rendered.coreHttp.respond('PATCH', `/api/chats/${id}`, () => ({
        body: { seq: 2, chat: chat(id, id) }
      }))
    )

  it.each<[string, Partial<ChatItem>, object, string, string]>([
    ['Pin', {}, { pinned: true }, 'chat.pinned', 'Pinned'],
    ['Unpin', { pinnedAt: 1 }, { pinned: false }, 'chat.pinned', 'Older'],
    ['Archive', {}, { archived: true }, 'chat.archived', 'Archived'],
    ['Unarchive', { archivedAt: 1 }, { archived: false }, 'chat.archived', 'Older']
  ])('%s writes one PATCH, and the row moves on the event', async (item, filed, body, type, group) => {
    const rendered = show([chat('c1', 'Trip to Cluj', filed)], {}, [], {
      'chat.groups.archivedOpen': 'true'
    })
    answerPatch(rendered, 'c1')

    await choose('Trip to Cluj', item)
    await waitFor(() => expect(patches(rendered)).toEqual([{ method: 'PATCH', path: '/api/chats/c1', body }]))
    expect(screen.queryByRole('list', { name: group })).not.toBeInTheDocument()

    await push(rendered, filing(type, 2, body))

    const list = await screen.findByRole('list', { name: group })
    expect(within(list).getByTitle('Trip to Cluj')).toBeInTheDocument()
    expect(patches(rendered)).toHaveLength(1)
  })

  describe('focus after a move', () => {
    const now = Date.now()
    const three = [
      chat('c1', 'First', { updatedAt: now }),
      chat('c2', 'Second', { updatedAt: now }),
      chat('c3', 'Third', { updatedAt: now })
    ]
    const menuByClick = async (title: string, item: string): Promise<void> => {
      screen.getByRole('button', { name: `Actions for ${title}` }).focus()
      await choose(title, item)
    }
    const menuByRightClick = async (title: string, item: string): Promise<void> => {
      row(title).focus()
      fireEvent.contextMenu(row(title))
      fireEvent.click(within(await screen.findByRole('menu')).getByRole('menuitem', { name: item }))
    }
    const searchButton = (): HTMLElement => screen.getByRole('button', { name: 'Search chats' })

    async function moveRow(
      chats: ChatItem[],
      title: string,
      item: 'Pin' | 'Archive',
      menu = menuByClick
    ): Promise<ReturnType<typeof renderWithStore>> {
      const rendered = show(chats)
      const id = chats.find((entry) => entry.title === title)!.id
      answerPatch(rendered, id)
      await screen.findByRole('list', { name: 'Chats' })
      await menu(title, item)
      await waitFor(() => expect(patches(rendered)).toHaveLength(1))
      await waitFor(() => expect(screen.queryByRole('menu')).not.toBeInTheDocument())
      await push(
        rendered,
        item === 'Pin'
          ? filing('chat.pinned', 2, { pinned: true }, id)
          : filing('chat.archived', 2, { archived: true }, id)
      )
      return rendered
    }

    it.each([
      ['…', menuByClick],
      ['a right-click', menuByRightClick]
    ])('goes to the next row when %s archived one with the focus', async (_, menu) => {
      await moveRow(three, 'Second', 'Archive', menu)

      await waitFor(() => expect(row('Third')).toHaveFocus())
    })

    it('goes to the row before when the last one is pinned', async () => {
      await moveRow(three, 'Third', 'Pin')

      await waitFor(() => expect(row('Second')).toHaveFocus())
    })

    it('passes over the branches that leave with the row', async () => {
      const branch = chat('c4', 'First (branch)', {
        updatedAt: now,
        branchedFrom: { chatId: 'c1', title: 'First' }
      })
      await moveRow([branch, ...three], 'First', 'Archive')

      await waitFor(() => expect(row('Second')).toHaveFocus())
    })

    it('goes to Search chats when no other row is drawn', async () => {
      await moveRow([three[0]!], 'First', 'Archive')

      await waitFor(() => expect(searchButton()).toHaveFocus())
    })

    it('stays in the message box', async () => {
      const rendered = show(three, { lastRoute: 'chat/c1' })
      answerPatch(rendered, 'c2')
      await screen.findByRole('list', { name: 'Chats' })
      await menuByClick('Second', 'Archive')
      await waitFor(() => expect(patches(rendered)).toHaveLength(1))
      await waitFor(() => expect(screen.queryByRole('menu')).not.toBeInTheDocument())
      const box = await screen.findByRole('textbox', { name: 'Message' })
      box.focus()

      await push(rendered, filing('chat.archived', 2, { archived: true }, 'c2'))

      await waitFor(() => expect(rowNames()).toEqual(['First', 'Third']))
      expect(box).toHaveFocus()
    })

    it('does not move when core refuses, which is logged', async () => {
      const error = vi.spyOn(console, 'error').mockImplementation(() => {})
      const rendered = show(three)
      rendered.coreHttp.respond('PATCH', '/api/chats/c2', () => ({
        status: 500,
        body: { error: 'internal', message: 'disk full' }
      }))
      await screen.findByRole('list', { name: 'Chats' })

      await menuByRightClick('Second', 'Archive')

      await waitFor(() => expect(error).toHaveBeenCalledWith('Could not archive the chat', expect.anything()))
      expect(rowNames()).toEqual(['First', 'Second', 'Third'])
      await waitFor(() => expect(row('Second')).toHaveFocus())
    })
  })

  it('Branch posts no seq and opens the new chat', async () => {
    const rendered = show([chat('c1', 'Trip to Cluj')])
    rendered.coreHttp.respond('POST', '/api/chats/c1/branch', () => ({
      status: 201,
      body: { chatId: 'c9', seq: 5 }
    }))

    fireEvent.click(within(await openActions('Trip to Cluj')).getByRole('menuitem', { name: 'Branch' }))

    await waitFor(() => expect(routePath(selectRoute(rendered.store.getState()))).toBe('chat/c9'))
    expect(coreWrites(rendered.coreHttp)).toContainEqual({
      method: 'POST',
      path: '/api/chats/c1/branch',
      body: {}
    })
  })

  it('a refused Branch is logged and leaves the route', async () => {
    const error = vi.spyOn(console, 'error').mockImplementation(() => {})
    const rendered = show([chat('c1', 'Trip to Cluj')])
    const before = routePath(selectRoute(rendered.store.getState()))
    rendered.coreHttp.respond('POST', '/api/chats/c1/branch', () => ({
      status: 400,
      body: { error: 'bad_request', message: 'seq must be a finished answer of this chat' }
    }))

    fireEvent.click(within(await openActions('Trip to Cluj')).getByRole('menuitem', { name: 'Branch' }))

    await waitFor(() => expect(error).toHaveBeenCalledWith('Could not branch the chat', expect.anything()))
    expect(routePath(selectRoute(rendered.store.getState()))).toBe(before)
  })

  it('asks before deleting, and deletes only on Delete', async () => {
    const rendered = show([chat('c1', 'Trip to Cluj')])
    rendered.coreHttp.respond('DELETE', '/api/chats/c1', () => ({ status: 204 }))
    const deletes = (): unknown[] =>
      coreWrites(rendered.coreHttp).filter((write) => write.method === 'DELETE')

    fireEvent.click(within(await openActions('Trip to Cluj')).getByRole('menuitem', { name: 'Delete' }))
    const dialog = await screen.findByRole('dialog', { name: 'Delete chat' })
    expect(
      within(dialog).getByText("Are you sure you want to delete “Trip to Cluj”? This can't be undone.")
    ).toBeInTheDocument()
    expect(within(dialog).queryByRole('button', { name: 'Close' })).toBeNull()
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Cancel' })).toHaveFocus())
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(deletes()).toEqual([])

    fireEvent.click(within(await openActions('Trip to Cluj')).getByRole('menuitem', { name: 'Delete' }))
    fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Delete' }))

    await waitFor(() =>
      expect(deletes()).toEqual([{ method: 'DELETE', path: '/api/chats/c1', body: undefined }])
    )
  })

  it('cuts a long title to 60 characters in the delete question', async () => {
    const long = 'abcdefghij'.repeat(7)
    show([chat('c1', long)])

    fireEvent.click(within(await openActions(long)).getByRole('menuitem', { name: 'Delete' }))
    const dialog = await screen.findByRole('dialog', { name: 'Delete chat' })

    expect(
      within(dialog).getByText(
        `Are you sure you want to delete “${long.slice(0, 60)}…”? This can't be undone.`
      )
    ).toBeInTheDocument()
  })

  describe('search', () => {
    const hit = (id: string, title: string, snippet: ChatItem['snippet']): ChatItem =>
      chat(id, title, { snippet })

    function showSearch(): ReturnType<typeof renderWithStore> {
      const rendered = show([chat('c2', 'Rust lifetimes, again'), chat('c1', 'Trip to Cluj')])
      rendered.coreHttp.respond('GET', '/api/chats', (request) => {
        const q = new URL(request.url).searchParams.get('q')
        if (q === null) return { body: { seq: 1, chats: [chat('c2', 'Rust lifetimes, again')] } }
        if (q === 'quant') {
          return {
            body: {
              seq: 1,
              chats: [
                hit('c1', 'Models', [
                  { text: 'GGUF ', match: false },
                  { text: 'quant', match: true },
                  { text: 'ization', match: false }
                ]),
                {
                  ...hit('c3', 'Escapes', [{ text: 'use <b>x</b> here', match: false }]),
                  branchedFrom: { chatId: 'c1', title: 'Models' }
                }
              ]
            }
          }
        }
        return { body: { seq: 1, chats: [] } }
      })
      return rendered
    }

    const searches = (rendered: ReturnType<typeof renderWithStore>): (string | null)[] =>
      rendered.coreHttp.requests
        .map((request) => new URL(request.url))
        .filter((url) => url.pathname === '/api/chats')
        .map((url) => url.searchParams.get('q'))
    const field = (): HTMLElement => screen.getByRole('textbox', { name: 'Search chats' })
    const typeQuery = (text: string): void => {
      fireEvent.click(screen.getByRole('button', { name: 'Search chats' }))
      fireEvent.change(field(), { target: { value: text } })
    }

    afterEach(() => {
      vi.useRealTimers()
    })

    it('asks core once, 200 ms after typing, and marks the match in each hit', async () => {
      const rendered = showSearch()
      await screen.findByRole('list', { name: 'Chats' })
      vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })

      typeQuery('qua')
      fireEvent.change(field(), { target: { value: 'quant' } })
      act(() => vi.advanceTimersByTime(199))
      expect(searches(rendered)).not.toContain('quant')
      act(() => vi.advanceTimersByTime(1))

      // vi.waitFor, not findBy: Testing Library's async helpers wait on a timer that is faked here.
      await vi.waitFor(() => expect(screen.getByText('quant', { selector: 'mark' })).toBeInTheDocument())
      expect(searches(rendered).filter((q) => q === 'quant')).toHaveLength(1)
      expect(searches(rendered)).not.toContain('qua')
    })

    it('shows markup in a snippet as typed text', async () => {
      showSearch()
      await screen.findByRole('list', { name: 'Chats' })
      vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })

      typeQuery('quant')
      act(() => vi.advanceTimersByTime(200))

      await vi.waitFor(() => expect(screen.getByText('use <b>x</b> here')).toBeInTheDocument())
    })

    it('says so when nothing matches, and shows the full list again once cleared', async () => {
      const rendered = showSearch()
      await screen.findByRole('list', { name: 'Chats' })
      vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })

      typeQuery('zzz')
      act(() => vi.advanceTimersByTime(200))
      await vi.waitFor(() => expect(screen.getByText('No chats found')).toBeInTheDocument())

      const before = searches(rendered).length
      fireEvent.change(field(), { target: { value: '' } })
      act(() => vi.advanceTimersByTime(200))
      await vi.waitFor(() => expect(rowNames()).toEqual(['Rust lifetimes, again']))
      expect(searches(rendered).slice(before)).not.toContain('')
    })

    it('lists a hit that is a branch as a top-level row', async () => {
      showSearch()
      await screen.findByRole('list', { name: 'Chats' })
      vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })

      typeQuery('quant')
      act(() => vi.advanceTimersByTime(200))

      await vi.waitFor(() => expect(rowNames()).toEqual(['Models', 'Escapes']))
      expect(screen.queryByRole('list', { name: /^Branches of/ })).not.toBeInTheDocument()
    })

    it('a search hit offers Branch too', async () => {
      showSearch()
      await screen.findByRole('list', { name: 'Chats' })
      vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })

      typeQuery('quant')
      act(() => vi.advanceTimersByTime(200))
      await vi.waitFor(() => expect(rowNames()).toEqual(['Models', 'Escapes']))
      vi.useRealTimers()

      expect(itemNames(await openActions('Models'))).toContain('Branch')
    })

    it('shows what a hit is now: Archived in its name, and Unpin after a pin', async () => {
      const models = chat('c1', 'Models', { updatedAt: 1 })
      const old = chat('c2', 'Old notes', { archivedAt: 1 })
      const rendered = show([models, old])
      rendered.coreHttp.respond('GET', '/api/chats', (request) => ({
        body: {
          seq: 1,
          chats: new URL(request.url).searchParams.has('q')
            ? [
                { ...models, snippet: [{ text: 'about quantization', match: false }] },
                { ...old, snippet: [{ text: 'more of it', match: false }] }
              ]
            : [models, old]
        }
      }))
      await screen.findByRole('list', { name: 'Chats' })
      vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
      typeQuery('quant')
      act(() => vi.advanceTimersByTime(200))
      await vi.waitFor(() => expect(rowNames()).toEqual(['Models', 'Old notes']))
      vi.useRealTimers()
      expect(row('Old notes')).toHaveAccessibleName('Old notes Archived more of it')
      expect(row('Models')).not.toHaveAccessibleName(/Archived/)

      await push(rendered, filing('chat.pinned', 2, { pinned: true }))

      // The stream is read and the store tells React on a later frame, so the menu may open before the pin is in it.
      const menu = await openActions('Models')
      await waitFor(() => expect(itemNames(menu)).toContain('Unpin'))
      expect(screen.getByText('about quantization')).toBeInTheDocument()
    })

    it('closes with Esc and returns focus to the search button', async () => {
      showSearch()
      await screen.findByRole('list', { name: 'Chats' })

      fireEvent.click(screen.getByRole('button', { name: 'Search chats' }))
      expect(field()).toHaveFocus()
      fireEvent.keyDown(field(), { key: 'Escape' })

      expect(screen.queryByRole('textbox', { name: 'Search chats' })).toBeNull()
      expect(screen.getByRole('button', { name: 'Search chats' })).toHaveFocus()
    })
  })
})

describe('Move to project', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  const now = Date.now()
  const projectOf = (id: string, name: string): ProjectItem => ({ id, name, instructions: '', createdAt: 1 })
  const taxes = projectOf('p1', 'Taxes')
  const kitchen = projectOf('p2', 'Kitchen')
  // Kitchen holds the newer chat, so it is first in the sidebar.
  const chats = [
    chat('c1', 'Stove', { projectId: 'p2', updatedAt: now }),
    chat('c2', 'Records', { projectId: 'p1', updatedAt: now - 1 }),
    chat('c3', 'First', { updatedAt: now - 2 }),
    chat('c4', 'Second', { updatedAt: now - 3 }),
    chat('c5', 'Third', { updatedAt: now - 4 })
  ]
  const unfolded = { 'chat.projects.open': '["p1","p2"]' }

  function showProjects(
    list: ChatItem[] = chats,
    storage: Record<string, string> = unfolded,
    projects: ProjectItem[] = [taxes, kitchen]
  ): ReturnType<typeof renderWithStore> {
    const rendered = show(list, {}, [], storage)
    rendered.coreHttp.answer('/api/projects', { seq: 1, projects })
    for (const item of list) {
      rendered.coreHttp.respond('PATCH', `/api/chats/${item.id}`, () => ({
        body: { seq: 2, chat: item }
      }))
    }
    return rendered
  }

  const projectsRegion = (): HTMLElement => screen.getByRole('region', { name: 'Projects' })
  const anyRow = (title: string): HTMLElement => screen.getByRole('button', { name: new RegExp(`^${title}`) })
  const moved = (seq: number, id: string, projectId: string): Event =>
    ({ type: 'chat.project', stream: `chat:${id}`, seq, v: 1, time: 10, data: { projectId } }) as Event
  const writes = (rendered: ReturnType<typeof renderWithStore>): unknown[] =>
    coreWrites(rendered.coreHttp).map(({ method, path, body }) => ({ method, path, body }))
  const patch = (id: string, projectId: string): object => ({
    method: 'PATCH',
    path: `/api/chats/${id}`,
    body: { projectId }
  })
  const closed = (): Promise<void> =>
    waitFor(() => {
      expect(screen.queryByRole('menu')).not.toBeInTheDocument()
    })
  const choiceNames = (): string[] =>
    screen.getAllByRole('menuitemradio').map((item) => item.textContent ?? '')

  /** Opens the submenu of a chat's … menu (or its right-click menu). */
  async function openMove(title: string, by: '…' | 'right-click' = '…'): Promise<void> {
    await screen.findByRole('button', { name: `Actions for ${title}` })
    // The projects are read with the chats; the rows wait for both.
    if (by === '…') {
      const actions = screen.getByRole('button', { name: `Actions for ${title}` })
      actions.focus()
      fireEvent.click(actions)
    } else {
      anyRow(title).focus()
      fireEvent.contextMenu(anyRow(title))
    }
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Move to project' }))
    await screen.findByRole('menuitemradio', { name: 'No project' })
  }
  const choose = (name: string): void => {
    fireEvent.click(screen.getByRole('menuitemradio', { name }))
  }

  it.each(['…', 'right-click'] as const)(
    'offers no project, the projects in the sidebar order and a new one from %s, the own one checked',
    async (by) => {
      const rendered = showProjects()

      await openMove('Records', by)

      expect(choiceNames()).toEqual(['No project', 'Kitchen', 'Taxes'])
      expect(screen.getByRole('menuitemradio', { name: 'Taxes' })).toHaveAttribute('aria-checked', 'true')
      expect(screen.getByRole('menuitemradio', { name: 'Kitchen' })).toHaveAttribute('aria-checked', 'false')
      expect(screen.getByRole('menuitemradio', { name: 'No project' })).toHaveAttribute(
        'aria-checked',
        'false'
      )
      const create = screen.getByRole('menuitem', { name: 'New project…' })
      const last = screen.getByRole('menuitemradio', { name: 'Taxes' })
      const separators = screen.getAllByRole('separator')
      expect(
        separators.some(
          (separator) =>
            last.compareDocumentPosition(separator) & Node.DOCUMENT_POSITION_FOLLOWING &&
            separator.compareDocumentPosition(create) & Node.DOCUMENT_POSITION_FOLLOWING
        )
      ).toBe(true)

      choose('Taxes')

      await closed()
      expect(writes(rendered)).toEqual([])
    }
  )

  it('checks No project for a chat without one', async () => {
    showProjects()

    await openMove('First')

    expect(screen.getByRole('menuitemradio', { name: 'No project' })).toHaveAttribute('aria-checked', 'true')
  })

  it('works by the keyboard: Right opens the submenu, Left closes it', async () => {
    const rendered = showProjects()
    await screen.findByRole('button', { name: 'Actions for First' })
    const actions = screen.getByRole('button', { name: 'Actions for First' })
    actions.focus()
    fireEvent.click(actions)
    const trigger = await screen.findByRole('menuitem', { name: 'Move to project' })

    trigger.focus()
    fireEvent.keyDown(trigger, { key: 'ArrowRight' })
    await waitFor(() => expect(screen.getByRole('menuitemradio', { name: 'No project' })).toHaveFocus())

    fireEvent.keyDown(document.activeElement!, { key: 'ArrowLeft' })
    await waitFor(() => expect(screen.queryByRole('menuitemradio')).not.toBeInTheDocument())
    expect(trigger).toHaveFocus()

    fireEvent.keyDown(trigger, { key: 'ArrowRight' })
    await waitFor(() => expect(screen.getByRole('menuitemradio', { name: 'No project' })).toHaveFocus())
    fireEvent.keyDown(document.activeElement!, { key: 'ArrowDown' })
    await waitFor(() => expect(screen.getByRole('menuitemradio', { name: 'Kitchen' })).toHaveFocus())
    fireEvent.keyDown(document.activeElement!, { key: 'Enter' })

    await waitFor(() => expect(writes(rendered)).toEqual([patch('c3', 'p2')]))
  })

  it('gives the focus of a chat moved out of Today to the nearest row, and unfolds its project', async () => {
    const rendered = showProjects(chats, {})
    await openMove('Second')

    choose('Taxes')
    await closed()
    await waitFor(() => expect(writes(rendered)).toEqual([patch('c4', 'p1')]))
    expect(within(projectsRegion()).getByRole('button', { name: 'Chats of Taxes' })).toHaveAttribute(
      'aria-expanded',
      'true'
    )
    await push(rendered, moved(2, 'c4', 'p1'))

    await waitFor(() => expect(within(projectsRegion()).getByTitle('Second')).toBeInTheDocument())
    await waitFor(() => expect(anyRow('Third')).toHaveFocus())
  })

  it('gives the focus of a chat moved out of a project to the row after it', async () => {
    const rendered = showProjects()
    await openMove('Stove', 'right-click')

    choose('No project')
    await closed()
    await waitFor(() => expect(writes(rendered)).toEqual([patch('c1', '')]))
    await push(rendered, moved(2, 'c1', ''))

    await waitFor(() =>
      expect(within(screen.getByRole('list', { name: 'Today' })).getByTitle('Stove')).toBeInTheDocument()
    )
    await waitFor(() => expect(anyRow('Records')).toHaveFocus())
  })

  it('leaves the row where it is when core refuses, which is logged', async () => {
    const error = vi.spyOn(console, 'error').mockImplementation(() => {})
    const rendered = showProjects()
    rendered.coreHttp.respond('PATCH', '/api/chats/c4', () => ({
      status: 404,
      body: { error: 'project_not_found', message: 'no such project' }
    }))
    await openMove('Second')

    choose('Taxes')

    await waitFor(() =>
      expect(error).toHaveBeenCalledWith('Could not move the chat to the project', expect.anything())
    )
    expect(within(screen.getByRole('list', { name: 'Today' })).getByTitle('Second')).toBeInTheDocument()
  })

  it('makes a new project for the chat, after a name in use, and leaves the page alone', async () => {
    const rendered = showProjects()
    const made = projectOf('p9', 'Garden')
    rendered.coreHttp.respond('POST', '/api/projects', (call) => {
      if ((call.body as { name: string }).name === 'Kitchen') {
        return { status: 409, body: { error: 'project_exists', message: 'a project has this name' } }
      }
      rendered.coreHttp.answer('/api/projects', { seq: 2, projects: [made, taxes, kitchen] })
      return { status: 201, body: { seq: 2, project: made } }
    })
    await openMove('Second')

    fireEvent.click(screen.getByRole('menuitem', { name: 'New project…' }))
    const dialog = await screen.findByRole('dialog', { name: 'New project' })
    const field = within(dialog).getByRole('textbox', { name: 'Name' })
    fireEvent.change(field, { target: { value: 'Kitchen' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))
    expect(await within(dialog).findByRole('alert')).toHaveTextContent(
      'There is already a project with this name.'
    )
    expect(writes(rendered).filter((write) => (write as { method: string }).method === 'PATCH')).toEqual([])

    fireEvent.change(field, { target: { value: 'Garden' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))

    await waitFor(() => expect(writes(rendered)).toContainEqual(patch('c4', 'p9')))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(routePath(selectRoute(rendered.store.getState()))).toBe('chat')
    await push(rendered, moved(2, 'c4', 'p9'))
    await waitFor(() => expect(within(projectsRegion()).getByTitle('Second')).toBeInTheDocument())
    await waitFor(() => expect(anyRow('Third')).toHaveFocus())
  })

  it('changes nothing when New project is cancelled', async () => {
    const rendered = showProjects()
    await openMove('Second')
    fireEvent.click(screen.getByRole('menuitem', { name: 'New project…' }))
    const dialog = await screen.findByRole('dialog', { name: 'New project' })

    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))

    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(writes(rendered)).toEqual([])
    expect(screen.getByRole('button', { name: 'Actions for Second' })).toHaveFocus()
  })

  it('moves a chat alone: its two branches become rows of their own where they were', async () => {
    const branch = (id: string, title: string): ChatItem =>
      chat(id, title, { updatedAt: now, branchedFrom: { chatId: 'c3', title: 'First' } })
    const source = chat('c3', 'First', { updatedAt: now })
    const rendered = showProjects([source, branch('c6', 'Branch one'), branch('c7', 'Branch two')])
    await openMove('First')

    choose('Taxes')
    await closed()
    await waitFor(() => expect(writes(rendered)).toEqual([patch('c3', 'p1')]))
    await push(rendered, moved(2, 'c3', 'p1'))

    await waitFor(() => expect(within(projectsRegion()).getByTitle('First')).toBeInTheDocument())
    const today = screen.getByRole('list', { name: 'Today' })
    expect(within(today).getByTitle('Branch one')).toBeInTheDocument()
    expect(within(today).getByTitle('Branch two')).toBeInTheDocument()
    expect(screen.queryByRole('list', { name: 'Branches of First' })).not.toBeInTheDocument()
    await waitFor(() => expect(anyRow('Branch one')).toHaveFocus())
  })
})

describe('search and projects', () => {
  const taxes: ProjectItem = { id: 'p1', name: 'Taxes 2026', instructions: '', createdAt: 1 }
  const records = chat('c1', 'Which records', { projectId: 'p1' })
  const deduction = chat('c2', 'Standard deduction', { projectId: 'p1', archivedAt: 5 })
  const trip = chat('c3', 'Trip to Cluj')

  async function searchFor(text: string, hits: ChatItem[]): Promise<void> {
    const rendered = show([records, deduction, trip])
    rendered.coreHttp.answer('/api/projects', { seq: 1, projects: [taxes] })
    rendered.coreHttp.respond('GET', '/api/chats', (call) => ({
      body: {
        seq: 1,
        chats: new URL(call.url).searchParams.has('q') ? hits : [records, deduction, trip]
      }
    }))
    await screen.findByRole('list', { name: 'Chats' })
    fireEvent.click(screen.getByRole('button', { name: 'Search chats' }))
    fireEvent.change(screen.getByRole('textbox', { name: 'Search chats' }), { target: { value: text } })
  }
  const hitTitles = (): string[] =>
    within(chatList())
      .getAllByRole('button', { name: (_, element) => element.hasAttribute('title') })
      .map((button) => button.getAttribute('title') ?? '')

  it("has the project's name on a line of its own above the snippet, and Archived by the title", async () => {
    await searchFor('forms', [{ ...deduction, snippet: [{ text: 'the forms', match: false }] }])

    await waitFor(() => expect(hitTitles()).toEqual(['Standard deduction']))
    expect(row('Standard deduction')).toHaveAccessibleName('Standard deduction Archived Taxes 2026 the forms')
  })

  it("adds the chats of a project whose name matches, after core's hits and in any case", async () => {
    await searchFor('tAXES', [trip])

    await waitFor(() => expect(hitTitles()).toEqual(['Trip to Cluj', 'Which records', 'Standard deduction']))
  })

  it('finds them by the name alone', async () => {
    await searchFor('2026', [])

    await waitFor(() => expect(hitTitles()).toEqual(['Which records', 'Standard deduction']))
    expect(screen.queryByText('No chats found')).not.toBeInTheDocument()
  })

  it('lists no chat twice', async () => {
    await searchFor('taxes', [records])

    await waitFor(() => expect(hitTitles()).toEqual(['Which records', 'Standard deduction']))
  })
})
