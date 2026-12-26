// UI state that several parts of the window share: where the window is (a route), whether the sidebar is shown, and where
// you've been (for Back / Forward).
// A slice is one feature's state plus the reducers that change it; Redux Toolkit writes the action types and
// action creators from the reducer names.
import { createSlice, type PayloadAction } from '@reduxjs/toolkit'
import type { TabId } from '@shared/settings'
import { sameRoute, type Route } from './route'

/** The Settings dialog's sections, in nav order. */
export const settingsSections = ['general', 'models', 'chat', 'prompts'] as const
export type SettingsSection = (typeof settingsSections)[number]

/** What Settings › Models shows: its list, or the page opened from it: a model's, or Get more models. */
export type ModelsPage = { page: 'list' } | { page: 'model'; id: string } | { page: 'more' }

/** What Settings › Prompts shows: its lists, or the editor of a file or of a new one. */
export type PromptsPage =
  { page: 'list' } | { page: 'edit'; name: string } | { page: 'new'; persona: boolean }

/** Where Settings opens: a section, and for Models and Prompts the page in it. */
export type SettingsTarget =
  | { section?: SettingsSection; page?: undefined }
  | { section: 'models'; page: 'more' }
  | { section: 'prompts'; page: PromptsPage }

export interface UiState {
  /** Where the window is: a tab and what is open in it. */
  route: Route
  /** Whether the user wants the sidebar; saved. */
  sidebarOpen: boolean
  /** The side panel needs the sidebar's room: it is hidden, and `sidebarOpen` keeps what the user chose. */
  sidebarYields: boolean
  /** Where Back goes, most recent last (a stack). Lives here, not in its own slice, because every move changes
   * the history and the route together. Not saved across restarts. */
  back: Route[]
  /** Where Forward goes after going back, most recent last; emptied by navigating somewhere new. */
  forward: Route[]
  /** Each tab's last route, so choosing a tab returns to what was open in it. Session only. */
  tabRoutes: Record<TabId, Route>
  /** The Settings dialog is open. Not saved: the app never reopens with a dialog in the way. */
  settingsOpen: boolean
  /** Which section the dialog shows. */
  settingsSection: SettingsSection
  /** Which page Settings › Models shows. */
  modelsPage: ModelsPage
  /** Which page Settings › Prompts shows. */
  promptsPage: PromptsPage
  /** The command palette (Ctrl+K) is open. Not saved. */
  paletteOpen: boolean
}

/** Enough to go back a long way, small enough that the history never grows without bound. */
export const historyLimit = 50

export const initialUiState: UiState = {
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
}

/** Moves to a route: the old one goes on the Back stack, and the tab remembers where it was left. */
function navigate(state: UiState, route: Route): void {
  if (sameRoute(route, state.route)) return
  state.back.push(state.route)
  if (state.back.length > historyLimit) state.back.shift()
  // A new move makes the old "forward" path meaningless, as in a browser.
  state.forward = []
  state.route = route
  state.tabRoutes[route.tab] = route
}

const isChat = (route: Route, chatId: string): boolean => route.tab === 'chat' && route.chatId === chatId

/** The routes without `chatId`'s and without one that would then stand beside its equal. */
function withoutChat(routes: Route[], chatId: string): Route[] {
  const kept: Route[] = []
  let removed = false
  for (const route of routes) {
    if (isChat(route, chatId)) {
      removed = true
      continue
    }
    const last = kept.at(-1)
    if (!removed || last === undefined || !sameRoute(last, route)) kept.push(route)
    removed = false
  }
  return kept
}

/** Puts `next` in the place of every route that matches, without a move: the tab shown stays the same. */
function replaceRoutes(state: UiState, matches: (route: Route) => boolean, next: Route): void {
  const replace = (route: Route): Route => (matches(route) ? next : route)
  state.route = replace(state.route)
  state.tabRoutes.chat = replace(state.tabRoutes.chat)
  state.back = state.back.map(replace)
  state.forward = state.forward.map(replace)
}

export const uiSlice = createSlice({
  name: 'ui',
  initialState: initialUiState,
  // Reducers look like they mutate `state`, but Redux Toolkit (via Immer) turns that into a new, immutable state.
  reducers: {
    navigated(state, action: PayloadAction<Route>) {
      navigate(state, action.payload)
    },
    /** Changes what is open without a history entry: a new chat that got its id is still the same place. */
    routeReplaced(state, action: PayloadAction<Route>) {
      if (sameRoute(action.payload, state.route)) return
      state.route = action.payload
      state.tabRoutes[action.payload.tab] = action.payload
    },
    tabSelected(state, action: PayloadAction<TabId>) {
      navigate(state, state.tabRoutes[action.payload])
    },
    wentBack(state) {
      const previous = state.back.pop()
      if (previous === undefined) return
      state.forward.push(state.route)
      state.route = previous
      state.tabRoutes[previous.tab] = previous
    },
    wentForward(state) {
      const next = state.forward.pop()
      if (next === undefined) return
      state.back.push(state.route)
      state.route = next
      state.tabRoutes[next.tab] = next
    },
    /** Takes a deleted chat out of the history: Back and Forward never lead to it. */
    chatForgotten(state, action: PayloadAction<string>) {
      const chatId = action.payload
      if (isChat(state.tabRoutes.chat, chatId)) state.tabRoutes.chat = { tab: 'chat' }
      for (const stack of ['back', 'forward'] as const) {
        const next = withoutChat(state[stack], chatId)
        if (next.length === state[stack].length) continue
        // The end of each stack stands beside the current route.
        while (next.length > 0 && sameRoute(next[next.length - 1], state.route)) next.pop()
        state[stack] = next
      }
    },
    /** Back and Forward lead nowhere any more. */
    historyCleared(state) {
      state.back = []
      state.forward = []
    },
    /** A new temporary chat got its id: wherever the window would lead to the new one, it leads to the chat. */
    temporaryChatStarted(state, action: PayloadAction<string>) {
      const empty: Route = { tab: 'chat', temporary: true }
      replaceRoutes(state, (route) => sameRoute(route, empty), { ...empty, chatId: action.payload })
    },
    /** A temporary chat is kept: an ordinary one now in the history too, where leaving it would still delete it. */
    chatKept(state, action: PayloadAction<string>) {
      const chatId = action.payload
      const temporary: Route = { tab: 'chat', chatId, temporary: true }
      replaceRoutes(state, (route) => sameRoute(route, temporary), { tab: 'chat', chatId })
    },
    /** Shows or hides it. Hidden for the side panel it comes back, and the panel closes (registerPanel). */
    sidebarToggled(state) {
      state.sidebarOpen = state.sidebarYields || !state.sidebarOpen
      state.sidebarYields = false
    },
    sidebarYieldsSet(state, action: PayloadAction<boolean>) {
      state.sidebarYields = action.payload
    },
    /** Opens on General, with Models and Prompts on their lists, unless a target says otherwise. */
    settingsOpened(state, action: PayloadAction<SettingsTarget | undefined>) {
      state.settingsOpen = true
      const target = action.payload
      state.settingsSection = target?.section ?? 'general'
      state.modelsPage = target?.section === 'models' && target.page ? { page: 'more' } : { page: 'list' }
      state.promptsPage = target?.section === 'prompts' && target.page ? target.page : { page: 'list' }
    },
    modelsPageOpened(state, action: PayloadAction<ModelsPage>) {
      state.modelsPage = action.payload
    },
    promptsPageOpened(state, action: PayloadAction<PromptsPage>) {
      state.promptsPage = action.payload
    },
    settingsSectionSelected(state, action: PayloadAction<SettingsSection>) {
      state.settingsSection = action.payload
      state.modelsPage = { page: 'list' }
      state.promptsPage = { page: 'list' }
    },
    paletteToggled(state) {
      state.paletteOpen = !state.paletteOpen
    },
    paletteClosed(state) {
      state.paletteOpen = false
    },
    settingsClosed(state) {
      state.settingsOpen = false
    }
  },
  selectors: {
    selectRoute: (state) => state.route,
    selectActiveTab: (state) => state.route.tab,
    /** Whether it is shown. */
    selectSidebarOpen: (state) => state.sidebarOpen && !state.sidebarYields,
    selectCanGoBack: (state) => state.back.length > 0,
    selectCanGoForward: (state) => state.forward.length > 0,
    selectSettingsOpen: (state) => state.settingsOpen,
    selectSettingsSection: (state) => state.settingsSection,
    selectModelsPage: (state) => state.modelsPage,
    selectPromptsPage: (state) => state.promptsPage,
    selectPaletteOpen: (state) => state.paletteOpen
  }
})

export const {
  navigated,
  routeReplaced,
  tabSelected,
  wentBack,
  wentForward,
  chatForgotten,
  historyCleared,
  temporaryChatStarted,
  chatKept,
  sidebarToggled,
  sidebarYieldsSet,
  settingsOpened,
  settingsSectionSelected,
  settingsClosed,
  modelsPageOpened,
  promptsPageOpened,
  paletteToggled,
  paletteClosed
} = uiSlice.actions
export const {
  selectRoute,
  selectActiveTab,
  selectSidebarOpen,
  selectCanGoBack,
  selectCanGoForward,
  selectSettingsOpen,
  selectSettingsSection,
  selectModelsPage,
  selectPromptsPage,
  selectPaletteOpen
} = uiSlice.selectors
