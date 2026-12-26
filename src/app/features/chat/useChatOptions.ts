import { useEffect, useReducer } from 'react'
import { useGetChatQuery, useGetConfigChatQuery, useUpdateChatMutation } from '@app/core/generated'
import type { ChatOptions } from '@app/core/generated'
import { useAppSelector } from '@app/store/hooks'
import { useComposerStorage } from './composerStorage'
import {
  defaultChatOptions,
  forModel,
  newChatOptions,
  newChatOptionsKey,
  parseChatOptions,
  sameOptions
} from './chatOptions'

// A new chat's options live in storage, which is not reactive: every mounted hook hears a write.
const newChatListeners = new Set<() => void>()

/**
 * A chat's answer options and the way to change them. A saved chat's are core's (`chat.options`); a new chat's wait
 * in storage until the first send, and start from what the last chat used and the effort and style last
 * chosen for `model`.
 */
export function useChatOptions(
  chatId: string | undefined,
  model: string | null
): {
  options: ChatOptions
  set(next: ChatOptions): Promise<void>
  /** Call when the chat's model changes: a new chat's stored choices take that model's effort and style (core does a saved chat's). */
  modelPicked(id: string): void
} {
  const saved = chatId !== undefined && chatId !== ''
  const temporary = useAppSelector(({ ui: { route } }) => route.tab === 'chat' && route.temporary === true)
  const storage = useComposerStorage(temporary)
  const { currentData: chat } = useGetChatQuery({ id: chatId ?? '' }, { skip: !saved })
  const { data: config } = useGetConfigChatQuery()
  const [updateChat] = useUpdateChatMutation()
  // Storage is not reactive: a write here bumps this so the screen shows it at once.
  const [, refresh] = useReducer((count: number) => count + 1, 0)
  useEffect(() => {
    newChatListeners.add(refresh)
    return () => {
      newChatListeners.delete(refresh)
    }
  }, [])

  const fromConfig = newChatOptions(config?.value, model)
  const options = saved
    ? (chat?.chat.options ?? defaultChatOptions)
    : (parseChatOptions(storage.get(newChatOptionsKey)) ?? fromConfig)

  async function set(next: ChatOptions): Promise<void> {
    if (sameOptions(next, options)) return
    if (saved) {
      await updateChat({ id: chatId, body: { options: next } }).unwrap()
      return
    }
    storage.set(newChatOptionsKey, sameOptions(next, fromConfig) ? null : JSON.stringify(next))
    newChatListeners.forEach((listener) => listener())
  }

  function modelPicked(id: string): void {
    const draft = saved ? null : parseChatOptions(storage.get(newChatOptionsKey))
    if (draft === null) return
    storage.set(newChatOptionsKey, JSON.stringify(forModel(draft, config?.value, id)))
    newChatListeners.forEach((listener) => listener())
  }

  return { options, set, modelPicked }
}
