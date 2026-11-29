import { useReducer } from 'react'
import { useGetChatQuery, useGetConfigChatQuery, useUpdateChatMutation } from '@app/core/generated'
import type { ChatOptions } from '@app/core/generated'
import { usePlatform } from '@app/platform/usePlatform'
import {
  defaultChatOptions,
  fromLastOptions,
  newChatOptionsKey,
  parseChatOptions,
  sameOptions
} from './chatOptions'

/** Whether this chat's answer options differ from the defaults. */
export function useAnswerOptionsChanged(chatId: string | undefined): boolean {
  return !sameOptions(useChatOptions(chatId).options, defaultChatOptions)
}

/**
 * A chat's answer options and the way to change them. A saved chat's are core's (`chat.options`); a new chat's wait
 * in storage until the first send, and start from what the last chat used.
 */
export function useChatOptions(chatId: string | undefined): {
  options: ChatOptions
  set(next: ChatOptions): Promise<void>
} {
  const saved = chatId !== undefined && chatId !== ''
  const { storage } = usePlatform()
  const { currentData: chat } = useGetChatQuery({ id: chatId ?? '' }, { skip: !saved })
  const { data: config } = useGetConfigChatQuery()
  const [updateChat] = useUpdateChatMutation()
  // Storage is not reactive: a write here bumps this so the screen shows it at once.
  const [, refresh] = useReducer((count: number) => count + 1, 0)

  const fromConfig = fromLastOptions(config?.value.lastOptions)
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
    refresh()
  }

  return { options, set }
}
