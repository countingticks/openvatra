import { describe, expect, it } from 'vitest'
import {
  chatForgotten,
  chatKept,
  historyLimit,
  initialUiState,
  navigated,
  routeReplaced,
  selectActiveTab,
  selectCanGoBack,
  selectCanGoForward,
  selectRoute,
  selectSidebarOpen,
  settingsClosed,
  settingsOpened,
  settingsSectionSelected,
  modelsPageOpened,
  promptsPageOpened,
  paletteClosed,
  paletteToggled,
  sidebarToggled,
  sidebarYieldsSet,
  tabSelected,
  temporaryChatStarted,
  uiSlice,
  wentBack,
  wentForward,
  type UiState
} from '@app/store/uiSlice'
import type { Route } from '@app/store/route'
import type { TabId } from '@shared/settings'

// A reducer is a pure function (state, action) → next state, so it's tested by calling it directly.
const reduce = uiSlice.reducer

/** The state after visiting these tabs in order, starting from Chat. */
const visit = (...ids: TabId[]): UiState =>
  ids.reduce((state, id) => reduce(state, tabSelected(id)), initialUiState)

/** The state after navigating to these routes in order, starting from Chat. */
const go = (...routes: Route[]): UiState =>
  routes.reduce((state, route) => reduce(state, navigated(route)), initialUiState)

const chat = (chatId: string): Route => ({ tab: 'chat', chatId })

describe('ui slice', () => {
  it('starts on Chat with the sidebar open and no history', () => {
    expect(reduce(undefined, { type: 'unknown' })).toEqual({
      route: { tab: 'chat' },
      sidebarOpen: true,
      sidebarYields: false,
      back: [],
      forward: [],
      tabRoutes: { chat: { tab: 'chat' }, code: { tab: 'code' }, automations: { tab: 'automations' } },
      settingsOpen: false,
      settingsSection: 'general',
      modelsPage: { page: 'list' },
      promptsPage: { page: 'list' },
      paletteOpen: false
    })
  })

  it('opens and closes the Settings dialog without changing the open tab', () => {
    const open = reduce(visit('code'), settingsOpened())
    expect(open).toMatchObject({ settingsOpen: true, route: { tab: 'code' } })
    expect(reduce(open, settingsClosed()).settingsOpen).toBe(false)
  })

  it('toggles and closes the command palette without touching the route or history', () => {
    const start = visit('code')
    const open = reduce(start, paletteToggled())
    expect(open.paletteOpen).toBe(true)
    expect(reduce(open, paletteToggled()).paletteOpen).toBe(false)
    expect(reduce(open, paletteClosed()).paletteOpen).toBe(false)
    expect(open).toMatchObject({ route: start.route, back: start.back, forward: start.forward })
  })

  it('opens Settings on General unless a section is named, and switches sections', () => {
    const onModels = reduce(initialUiState, settingsOpened({ section: 'models' }))
    expect(onModels.settingsSection).toBe('models')
    expect(reduce(onModels, settingsSectionSelected('general')).settingsSection).toBe('general')
    expect(reduce(onModels, settingsOpened()).settingsSection).toBe('general')
  })

  it('settingsOpened() resets the page; a target sets section and page', () => {
    const target = reduce(initialUiState, settingsOpened({ section: 'models', page: 'more' }))
    expect(target).toMatchObject({ settingsSection: 'models', modelsPage: { page: 'more' } })

    expect(reduce(target, settingsOpened())).toMatchObject({
      settingsSection: 'general',
      modelsPage: { page: 'list' },
      paletteOpen: false
    })
    expect(reduce(target, modelsPageOpened({ page: 'list' })).modelsPage).toEqual({ page: 'list' })
  })

  it('goes to the Models list when a section is selected, Models included', () => {
    const more = reduce(initialUiState, settingsOpened({ section: 'models', page: 'more' }))
    expect(reduce(more, settingsSectionSelected('models')).modelsPage).toEqual({ page: 'list' })
    expect(reduce(more, settingsSectionSelected('chat')).modelsPage).toEqual({ page: 'list' })
  })

  it("goes to the Models list from a model's page when Models is selected", () => {
    const onModel = reduce(
      reduce(initialUiState, settingsOpened({ section: 'models' })),
      modelsPageOpened({ page: 'model', id: 'm' })
    )
    expect(onModel.modelsPage).toEqual({ page: 'model', id: 'm' })

    expect(reduce(onModel, settingsSectionSelected('models')).modelsPage).toEqual({ page: 'list' })
  })

  it.each([
    ['the Prompts section', { section: 'prompts' } as const, { page: 'list' }],
    [
      'a prompt',
      { section: 'prompts', page: { page: 'edit', name: 'tutor' } } as const,
      { page: 'edit', name: 'tutor' }
    ],
    [
      'a new persona',
      { section: 'prompts', page: { page: 'new', persona: true } } as const,
      { page: 'new', persona: true }
    ]
  ])('opens Settings on %s', (_name, target, page) => {
    const open = reduce(initialUiState, settingsOpened(target))

    expect(open).toMatchObject({
      settingsSection: 'prompts',
      promptsPage: page,
      modelsPage: { page: 'list' }
    })
    expect(reduce(open, settingsOpened()).promptsPage).toEqual({ page: 'list' })
  })

  it("keeps Models' page apart from Prompts'", () => {
    const models = reduce(initialUiState, settingsOpened({ section: 'models', page: 'more' }))
    expect(models.promptsPage).toEqual({ page: 'list' })

    const editing = reduce(models, promptsPageOpened({ page: 'edit', name: 'tutor' }))
    expect(editing.modelsPage).toEqual({ page: 'more' })
    expect(reduce(editing, modelsPageOpened({ page: 'list' })).promptsPage).toEqual({
      page: 'edit',
      name: 'tutor'
    })

    expect(reduce(editing, settingsSectionSelected('prompts'))).toMatchObject({
      promptsPage: { page: 'list' },
      modelsPage: { page: 'list' }
    })
  })

  it('switches to the selected tab', () => {
    expect(reduce(initialUiState, tabSelected('automations')).route).toEqual({ tab: 'automations' })
  })

  it('closes the sidebar, then opens it again', () => {
    const closed = reduce(initialUiState, sidebarToggled())
    expect(closed.sidebarOpen).toBe(false)
    expect(reduce(closed, sidebarToggled()).sidebarOpen).toBe(true)
  })

  it.each([true, false])('hides a yielding sidebar, and a toggle brings it back (it was open: %s)', (was) => {
    const yielding = reduce({ ...initialUiState, sidebarOpen: was }, sidebarYieldsSet(true))
    expect(yielding.sidebarOpen).toBe(was)
    expect(selectSidebarOpen({ ui: yielding })).toBe(false)

    const back = reduce(yielding, sidebarToggled())
    expect(back).toMatchObject({ sidebarOpen: true, sidebarYields: false })
    expect(selectSidebarOpen({ ui: back })).toBe(true)
  })

  it('never changes the state it was given', () => {
    const before = structuredClone(initialUiState)
    reduce(initialUiState, tabSelected('code'))
    expect(initialUiState).toEqual(before)
  })

  it('reads its values from the whole app state', () => {
    const route: Route = { tab: 'automations', triggerId: 't' }
    const state = { ui: { ...initialUiState, route, sidebarOpen: false } }
    expect(selectActiveTab(state)).toBe('automations')
    expect(selectRoute(state)).toBe(route)
    expect(selectSidebarOpen(state)).toBe(false)
  })
})

describe('back and forward', () => {
  it('remembers where you came from', () => {
    const state = visit('code', 'automations')

    expect(state.back).toEqual([{ tab: 'chat' }, { tab: 'code' }])
    expect(selectCanGoBack({ ui: state })).toBe(true)
    expect(selectCanGoForward({ ui: state })).toBe(false)
  })

  it('goes back one step at a time, and forward again', () => {
    let state = visit('code', 'automations')

    state = reduce(state, wentBack())
    expect(state.route).toEqual({ tab: 'code' })
    state = reduce(state, wentBack())
    expect(state.route).toEqual({ tab: 'chat' })

    state = reduce(state, wentForward())
    expect(state.route).toEqual({ tab: 'code' })
    state = reduce(state, wentForward())
    expect(state.route).toEqual({ tab: 'automations' })
  })

  it('forgets the forward path when you choose a new tab after going back, as a browser does', () => {
    let state = visit('code', 'automations')
    state = reduce(state, wentBack())

    state = reduce(state, tabSelected('automations'))

    expect(state.forward).toEqual([])
    expect(state.back).toEqual([{ tab: 'chat' }, { tab: 'code' }])
  })

  it('does nothing when there is nowhere to go', () => {
    expect(reduce(initialUiState, wentBack())).toEqual(initialUiState)
    expect(reduce(initialUiState, wentForward())).toEqual(initialUiState)
  })

  it('does not record selecting the tab that is already open', () => {
    expect(visit('chat').back).toEqual([])
  })

  it(`keeps at most ${historyLimit} steps`, () => {
    const many = Array.from({ length: historyLimit + 10 }, (_, i): TabId => (i % 2 ? 'chat' : 'code'))

    expect(visit(...many).back).toHaveLength(historyLimit)
  })

  it('records a move to a chat id, and clears forward', () => {
    let state = go(chat('a'), chat('b'))
    state = reduce(state, wentBack())
    expect(state.forward).toEqual([chat('b')])

    state = reduce(state, navigated(chat('c')))

    expect(state.route).toEqual(chat('c'))
    expect(state.back).toEqual([{ tab: 'chat' }, chat('a')])
    expect(state.forward).toEqual([])
  })

  it('changes nothing when navigating to the current route', () => {
    const state = go(chat('a'))

    expect(reduce(state, navigated(chat('a')))).toBe(state)
  })

  it("returns to a tab's last route when it is selected again", () => {
    const state = reduce(reduce(go(chat('a')), tabSelected('code')), tabSelected('chat'))

    expect(state.route).toEqual(chat('a'))
  })

  it('does nothing when the open tab is selected while it shows an id', () => {
    const state = go(chat('a'))

    expect(reduce(state, tabSelected('chat'))).toBe(state)
  })

  it("updates the tab's remembered route on Back and Forward", () => {
    let state = reduce(go(chat('a'), chat('b')), wentBack())
    state = reduce(reduce(state, tabSelected('code')), tabSelected('chat'))
    expect(state.route).toEqual(chat('a'))

    state = reduce(reduce(go(chat('a'), chat('b')), wentBack()), wentForward())
    state = reduce(reduce(state, tabSelected('code')), tabSelected('chat'))
    expect(state.route).toEqual(chat('b'))
  })

  it(`keeps at most ${historyLimit} steps when navigating`, () => {
    const many = Array.from({ length: historyLimit + 10 }, (_, i) => chat(String(i)))

    expect(go(...many).back).toHaveLength(historyLimit)
  })

  describe('forgetting a chat', () => {
    const temporary: Route = { tab: 'chat', chatId: 't', temporary: true }

    it('goes Back to the place before a temporary chat that was left', () => {
      const state = reduce(go(chat('a'), temporary, chat('b')), chatForgotten('t'))

      expect(state.route).toEqual(chat('b'))
      expect(reduce(state, wentBack()).route).toEqual(chat('a'))
    })

    it('takes it out of Forward', () => {
      const state = reduce(reduce(go(chat('a'), temporary), wentBack()), chatForgotten('t'))

      expect(state).toMatchObject({ route: chat('a'), back: [{ tab: 'chat' }], forward: [] })
    })

    it('leaves one of two equal neighbours, the current route included', () => {
      const inStack = reduce(go(chat('a'), temporary, chat('a'), chat('b')), chatForgotten('t'))
      expect(inStack.back).toEqual([{ tab: 'chat' }, chat('a')])

      const atRoute = reduce(go(chat('a'), temporary, chat('a')), chatForgotten('t'))
      expect(atRoute.back).toEqual([{ tab: 'chat' }])

      const ahead = go(chat('a'), temporary, chat('a'), chat('b'))
      const back = reduce(reduce(reduce(ahead, wentBack()), wentBack()), wentBack())
      expect(reduce(back, chatForgotten('t')).forward).toEqual([chat('b')])
    })

    it('leaves a new chat in the Chat tab when it was the one open there', () => {
      const state = reduce(reduce(go(temporary), tabSelected('code')), chatForgotten('t'))

      expect(state.route).toEqual({ tab: 'code' })
      expect(state.tabRoutes.chat).toEqual({ tab: 'chat' })
      expect(state.back).toEqual([{ tab: 'chat' }])
    })

    it('changes nothing for a chat that was never open', () => {
      const state = go(chat('a'), chat('b'))

      expect(reduce(state, chatForgotten('t'))).toBe(state)
    })
  })

  it('gives a new temporary chat its id, and makes it ordinary, wherever it stands', () => {
    const empty: Route = { tab: 'chat', temporary: true }
    const started = reduce(reduce(go(empty), tabSelected('code')), temporaryChatStarted('t'))
    const temporary: Route = { ...empty, chatId: 't' }
    expect(started).toMatchObject({ route: { tab: 'code' }, back: [{ tab: 'chat' }, temporary] })
    expect(started.tabRoutes.chat).toEqual(temporary)

    const kept = reduce(started, chatKept('t'))
    expect(kept).toMatchObject({ route: { tab: 'code' }, back: [{ tab: 'chat' }, chat('t')] })
    expect(kept.tabRoutes.chat).toStrictEqual(chat('t'))
  })

  it('replaces a new chat with its id without a Back entry', () => {
    const state = reduce(initialUiState, routeReplaced(chat('c1')))

    expect(selectRoute({ ui: state })).toEqual(chat('c1'))
    expect(selectCanGoBack({ ui: state })).toBe(false)
    expect(state.tabRoutes.chat).toEqual(chat('c1'))
  })
})
