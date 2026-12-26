// Deletes a temporary chat when it is left: when the Chat tab stops being on it. Another tab, Settings, a hidden window
// and the tray leave the Chat tab where it is, so an answer goes on there.
import { connectionChanged } from '@app/core/connectionSlice'
import { coreApi } from '@app/core/coreApi'
import { coreEvent } from '@app/core/events'
import type { PlatformStorage } from '@app/platform/platform'
import type { Route } from '@app/store/route'
import type { AppDispatch, AppStartListening, RootState } from '@app/store/store'
import { chatForgotten, chatKept, routeReplaced } from '@app/store/uiSlice'
import { chatIdOf } from '@app/features/runs'
import { endTemporary, takeNewChat, type TemporaryStorage } from './composerStorage'

type ChatRoute = Extract<Route, { tab: 'chat' }>

/** Where the Chat tab is, whichever tab is shown. */
function chatRoute(state: RootState): ChatRoute {
  const route = state.ui.tabRoutes.chat
  return route.tab === 'chat' ? route : { tab: 'chat' }
}

/** Whether going from one place to the other leaves a temporary chat, or a new one that has no message yet. */
function leaves(from: ChatRoute, to: ChatRoute): boolean {
  if (!from.temporary) return false
  // The same chat without `temporary` is one that was kept.
  return from.chatId ? to.chatId !== from.chatId : !to.temporary
}

/** Deletes a temporary chat that was left. Nobody waits for it: what fails is deleted by core later. */
export function deleteTemporaryChat(id: string, dispatch: AppDispatch): void {
  dispatch(coreApi.endpoints.deleteChat.initiate({ id }, { track: false }))
    .unwrap()
    .catch((error: { status?: unknown }) => {
      if (error.status !== 404) console.error('Could not delete a temporary chat', error)
    })
}

/** Deletes uploads that no message has; one that a message got meanwhile is refused, and goes with its chat. */
export function deleteUploads(ids: string[], dispatch: AppDispatch): void {
  for (const id of ids) {
    void dispatch(coreApi.endpoints.deleteAttachment.initiate({ id }, { track: false }))
  }
}

/** Makes the empty new chat on screen a temporary one, or an ordinary one again; what is in its message box stays there. */
export function setTemporary(on: boolean, storage: PlatformStorage, dispatch: AppDispatch): void {
  // The content first: the message box looks for it where the route says.
  if (on) takeNewChat(storage)
  else endTemporary(storage)?.keep(undefined)
  dispatch(routeReplaced(on ? { tab: 'chat', temporary: true } : { tab: 'chat' }))
}

/** A Save on its way: `left` once the user has left the chat, with what its message box held. */
interface Saving {
  left: { box: TemporaryStorage | undefined } | null
}

export function registerTemporaryChat(startListening: AppStartListening): void {
  // Whether these chats go is decided when core answers: leaving right after Save must not delete the chat.
  const saving = new Map<string, Saving>()

  function drop(box: TemporaryStorage | undefined, chatId: string | undefined, dispatch: AppDispatch): void {
    deleteUploads(box?.drop() ?? [], dispatch)
    if (chatId) deleteTemporaryChat(chatId, dispatch)
  }

  startListening({
    predicate: (_action, now, before) =>
      now.ui.tabRoutes.chat !== before.ui.tabRoutes.chat && leaves(chatRoute(before), chatRoute(now)),
    effect: (_action, api) => {
      const { chatId } = chatRoute(api.getOriginalState())
      const box = endTemporary(api.extra.platform.storage)
      if (chatId) api.dispatch(chatForgotten(chatId))
      const save = chatId ? saving.get(chatId) : undefined
      if (save) save.left = { box }
      else drop(box, chatId, api.dispatch)
    }
  })

  function keep(chatId: string, state: RootState, dispatch: AppDispatch, storage: PlatformStorage): void {
    const route = chatRoute(state)
    // Before the route changes, so that the message box finds its content where it looks for it next.
    if (route.temporary && route.chatId === chatId) endTemporary(storage)?.keep(chatId)
    dispatch(chatKept(chatId))
  }

  startListening({
    actionCreator: coreEvent,
    effect: (action, api) => {
      const event = action.payload
      const chatId = chatIdOf(event)
      if (event.type !== 'chat.temporary' || event.data.temporary || chatId === null) return
      keep(chatId, api.getState(), api.dispatch, api.extra.platform.storage)
    }
  })

  const { updateChat } = coreApi.endpoints
  startListening({
    matcher: updateChat.matchPending,
    effect: (action) => {
      const { id, body } = action.meta.arg.originalArgs
      if (body.temporary === false) saving.set(id, { left: null })
    }
  })
  startListening({
    matcher: updateChat.matchFulfilled,
    effect: (action, api) => {
      const { id, body } = action.meta.arg.originalArgs
      if (body.temporary !== false) return
      saving.get(id)?.left?.box?.keep(id)
      saving.delete(id)
      keep(id, api.getState(), api.dispatch, api.extra.platform.storage)
    }
  })
  startListening({
    matcher: updateChat.matchRejected,
    effect: (action, api) => {
      const { id, body } = action.meta.arg.originalArgs
      if (body.temporary !== false) return
      const left = saving.get(id)?.left
      saving.delete(id)
      if (left) drop(left.box, id, api.dispatch)
    }
  })

  // A window that crashed or was reloaded had no chance to delete its own.
  startListening({
    actionCreator: connectionChanged,
    effect: async (action, api) => {
      if (action.payload === null) return
      api.unsubscribe()
      await api
        .dispatch(coreApi.endpoints.deleteTemporaryChats.initiate(undefined, { track: false }))
        .unwrap()
        .catch((error: unknown) => console.error('Could not delete the temporary chats', error))
    }
  })
}
