// Keeps the sidebar's chat list current from core's events, the way runs/sync.ts keeps a transcript: events past the
// list's seq are applied, and events that arrive while the list loads wait for it.
import type { ChatList, Event } from '@app/core/generated'
import { coreApi } from '@app/core/coreApi'
import { coreEvent, logReplaced } from '@app/core/events'
import { applyFiling, chatIdOf, runIdOf } from '@app/features/runs'
import type { AppDispatch, AppStartListening } from '@app/store/store'
import { chatForgotten, historyCleared, routeReplaced, selectRoute } from '@app/store/uiSlice'

// The full list; a search (q) is a separate entry the events don't patch.
const listArg = {}

/** The list with the event applied, and whether the event names a chat the list doesn't have yet. */
function applyListEvent(list: ChatList, event: Event): { list: ChatList; missing: boolean } {
  const chatId = chatIdOf(event)
  if (event.seq === undefined || event.seq <= list.seq) return { list, missing: false }
  const next: ChatList = { seq: event.seq, chats: list.chats }
  const index = list.chats.findIndex((chat) => chat.id === chatId)
  if (index === -1) {
    // A kept chat has been in no list so far.
    const { type } = event
    return {
      list: next,
      // An import's chats come without events of their own.
      missing:
        type === 'run.queued' ||
        type === 'input.received' ||
        type === 'chat.temporary' ||
        type === 'chats.imported'
    }
  }
  const chat = list.chats[index]!
  const runId = runIdOf(event)
  const active = chat.activeRun
  const replace = (changed: typeof chat): ChatList => ({
    ...next,
    chats: list.chats.map((item, i) => (i === index ? changed : item))
  })
  const toTop = (changed: typeof chat): ChatList => ({
    ...next,
    chats: [changed, ...list.chats.filter((_, i) => i !== index)]
  })
  switch (event.type) {
    case 'run.queued':
      return {
        list: runId === null ? next : replace({ ...chat, activeRun: { id: runId, state: 'queued' } }),
        missing: false
      }
    case 'run.started':
    case 'run.resumed':
      return {
        list:
          active && active.id === runId
            ? replace({ ...chat, activeRun: { ...active, state: 'running' } })
            : next,
        missing: false
      }
    case 'run.paused':
      return {
        list:
          active && active.id === runId
            ? replace({ ...chat, activeRun: { ...active, state: 'interrupted' } })
            : next,
        missing: false
      }
    case 'input.received':
      return { list: toTop({ ...chat, updatedAt: event.time }), missing: false }
    case 'run.finished':
      return {
        list: toTop({
          ...chat,
          updatedAt: event.time,
          activeRun: active && active.id === runId ? null : active
        }),
        missing: false
      }
    case 'chat.titled':
      // A model-made title never replaces one the user chose.
      if (event.data.source === 'auto' && chat.titleSource === 'user') return { list: next, missing: false }
      return {
        list: replace({ ...chat, title: event.data.title, titleSource: event.data.source }),
        missing: false
      }
    case 'chat.model':
      return { list: replace({ ...chat, model: event.data.model }), missing: false }
    case 'chat.pinned':
    case 'chat.archived':
    case 'chat.project': {
      const filed = { ...chat }
      applyFiling(filed, event)
      return { list: replace(filed), missing: false }
    }
    case 'chat.deleted':
      return { list: { ...next, chats: list.chats.filter((_, i) => i !== index) }, missing: false }
    default:
      return { list: next, missing: false }
  }
}

function refetch(dispatch: AppDispatch): void {
  void dispatch(coreApi.endpoints.listChats.initiate(listArg, { subscribe: false, forceRefetch: true }))
}

function apply(events: Event[], list: ChatList, dispatch: AppDispatch): void {
  let next = list
  let missing = false
  for (const event of events) {
    const applied = applyListEvent(next, event)
    next = applied.list
    missing ||= applied.missing
  }
  if (next !== list) dispatch(coreApi.util.updateQueryData('listChats', listArg, () => next))
  // One refetch brings in every chat the list didn't have.
  if (missing) refetch(dispatch)
}

const isFullList = (arg: { q?: string }): boolean => arg.q === undefined

export function registerChatList(startListening: AppStartListening): void {
  // The events that arrived while the list was loading, in arrival order.
  let held: Event[] = []
  // The temporary chats: no list has them, so their events say nothing of it.
  const temporary = new Set<string>()

  startListening({
    actionCreator: coreEvent,
    effect: (action, api) => {
      const event = action.payload
      const chatId = chatIdOf(event)
      if (chatId !== null) {
        if (event.type === 'chat.created' && event.data.temporary) temporary.add(chatId)
        else if (event.type === 'chat.temporary' || event.type === 'chat.deleted') temporary.delete(chatId)
      }
      // The open chat was deleted (here or elsewhere): its screen has nothing left to show.
      if (event.type === 'chat.deleted') {
        const route = selectRoute(api.getState())
        if (route.tab === 'chat' && route.chatId && route.chatId === chatId) {
          api.dispatch(routeReplaced({ tab: 'chat' }))
        }
      }
      if (event.type === 'chats.imported') api.dispatch(coreApi.util.invalidateTags(['projects']))
      if (event.seq === undefined) return
      if (chatId !== null && temporary.has(chatId)) return
      const entry = coreApi.endpoints.listChats.select(listArg)(api.getState())
      if (entry.status === 'pending') {
        // The list on its way may or may not hold this event; decide when it lands.
        held.push(event)
      } else if (entry.status === 'fulfilled' && entry.data !== undefined) {
        apply([event], entry.data, api.dispatch)
      }
      // No list: the sidebar fetches it whole when it shows.
    }
  })

  // A restore or its undo: history is of the data that was, and the open chat may not be in this one.
  startListening({
    actionCreator: logReplaced,
    effect: async (_action, api) => {
      temporary.clear()
      api.dispatch(historyCleared())
      const route = api.getState().ui.tabRoutes.chat
      if (route.tab !== 'chat' || !route.chatId) return
      const { chatId } = route
      const { error } = await api.dispatch(
        coreApi.endpoints.getChat.initiate({ id: chatId }, { forceRefetch: true, subscribe: false })
      )
      if (error === undefined || !('status' in error) || error.status !== 404) return
      api.dispatch(chatForgotten(chatId))
      const shown = selectRoute(api.getState())
      if (shown.tab === 'chat' && shown.chatId === chatId) api.dispatch(routeReplaced({ tab: 'chat' }))
    }
  })

  startListening({
    matcher: coreApi.endpoints.listChats.matchFulfilled,
    effect: (action, api) => {
      if (!isFullList(action.meta.arg.originalArgs)) return
      const events = held
      held = []
      const data = coreApi.endpoints.listChats.select(listArg)(api.getState()).data
      if (events.length === 0 || data === undefined) return
      // Each is still seq-gated: those the new list already holds change nothing.
      apply(events, data, api.dispatch)
    }
  })

  startListening({
    matcher: coreApi.endpoints.listChats.matchRejected,
    effect: (action) => {
      // A request skipped because one is already on its way is not the answer the held events wait for.
      if (action.meta.condition || !isFullList(action.meta.arg.originalArgs)) return
      held = []
    }
  })
}
