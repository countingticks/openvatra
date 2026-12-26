// Where a message box keeps its draft, quotes and files. An ordinary chat's are in the platform's storage, which
// survives a restart. A temporary chat's are in memory: on disk they would outlive the chat.
import type { Attachment } from '@app/core/generated'
import type { PlatformStorage } from '@app/platform/platform'
import { usePlatform } from '@app/platform/usePlatform'
import { newChatOptionsKey, parseChatOptions } from './chatOptions'

export const draftKey = (chatId: string | undefined): string => `chat.draft:${chatId || 'new'}`
export const quotesKey = (chatId: string | undefined): string => `chat.quotes:${chatId || 'new'}`
const filesPrefix = 'chat.attachments:'
export const filesKey = (chatId: string | undefined): string => `${filesPrefix}${chatId || 'new'}`

const boxKeys = (chatId: string | undefined): string[] => [
  draftKey(chatId),
  quotesKey(chatId),
  filesKey(chatId)
]

function isAttachment(item: unknown): item is Attachment {
  if (typeof item !== 'object' || item === null) return false
  const a = item as Record<string, unknown>
  return (
    typeof a.id === 'string' &&
    typeof a.name === 'string' &&
    typeof a.mime === 'string' &&
    typeof a.size === 'number' &&
    typeof a.tokens === 'number' &&
    (a.kind === 'text' || a.kind === 'image')
  )
}

/** A stored value that is not a list of attachments reads as none. */
export function parseAttachments(raw: string | null): Attachment[] {
  if (raw === null) return []
  try {
    const list: unknown = JSON.parse(raw)
    return Array.isArray(list) && list.every(isAttachment) ? list : []
  } catch {
    return []
  }
}

/** One temporary chat's storage, from its empty box until it is kept or left. */
export interface TemporaryStorage extends PlatformStorage {
  /** The chat is an ordinary one now: what is here moves to the platform's storage, and what is still written here goes there. */
  keep(chatId: string | undefined): void
  /** The chat was left: empties it for good. Returns the ids of the files that were uploaded and not sent. */
  drop(): string[]
}

interface Fate {
  /** It was left: what is still written to it is lost. */
  left: boolean
  /** Where its content went when it was kept. */
  keptIn: PlatformStorage | null
  /** The storage its first content was taken from. */
  takenFrom: PlatformStorage | null
}

const fates = new WeakMap<PlatformStorage, Fate>()
/** The open temporary chat's storage, by the platform's. */
const open = new WeakMap<PlatformStorage, TemporaryStorage>()

function createTemporary(platform: PlatformStorage, take: boolean): TemporaryStorage {
  const values = new Map<string, string>()
  // A new chat's options hold no text of the chat but these, so the others stay in the platform's storage.
  let instructions = ''
  const fate: Fate = { left: false, keptIn: null, takenFrom: take ? platform : null }
  const theirOptions = (): ReturnType<typeof parseChatOptions> =>
    parseChatOptions(platform.get(newChatOptionsKey))
  const setTheirOptions = (options: ReturnType<typeof parseChatOptions>): void =>
    platform.set(newChatOptionsKey, options && JSON.stringify(options))

  if (take) {
    for (const key of boxKeys(undefined)) {
      const value = platform.get(key)
      if (value === null) continue
      values.set(key, value)
      platform.set(key, null)
    }
    const options = theirOptions()
    if (options?.instructions) {
      instructions = options.instructions
      setTheirOptions({ ...options, instructions: '' })
    }
  }

  const storage: TemporaryStorage = {
    get(key) {
      if (fate.keptIn) return fate.keptIn.get(key)
      if (key !== newChatOptionsKey) return values.get(key) ?? null
      const options = theirOptions()
      return options && JSON.stringify({ ...options, instructions })
    },
    set(key, value) {
      if (fate.keptIn) return fate.keptIn.set(key, value)
      if (fate.left) return
      if (key !== newChatOptionsKey) {
        if (value === null) values.delete(key)
        else values.set(key, value)
        return
      }
      const mine = parseChatOptions(value)
      instructions = mine?.instructions ?? ''
      // An ordinary new chat's own instructions wait there for it.
      const theirs = theirOptions()
      if (theirs?.instructions) setTheirOptions({ ...(mine ?? theirs), instructions: theirs.instructions })
      else setTheirOptions(mine && { ...mine, instructions: '' })
    },
    keep(chatId) {
      const keys = boxKeys(chatId)
      if (!keys.some((key) => values.has(key)) && keys.some((key) => platform.get(key) !== null)) {
        // An empty box gives way to the draft that waits there.
        fate.left = true
        return
      }
      for (const key of keys) platform.set(key, values.get(key) ?? null)
      const options = theirOptions()
      if (options && instructions !== '') setTheirOptions({ ...options, instructions })
      fate.keptIn = platform
      values.clear()
    },
    drop() {
      const files = [...values].flatMap(([key, value]) =>
        key.startsWith(filesPrefix) ? parseAttachments(value) : []
      )
      fate.left = true
      values.clear()
      instructions = ''
      return files.map((file) => file.id)
    }
  }
  fates.set(storage, fate)
  return storage
}

/** The open temporary chat's storage. */
export function temporaryStorage(platform: PlatformStorage): TemporaryStorage {
  let storage = open.get(platform)
  if (storage === undefined) {
    storage = createTemporary(platform, false)
    open.set(platform, storage)
  }
  return storage
}

/** Makes the empty new chat temporary: its draft, quotes, files and instructions leave the platform's storage. */
export function takeNewChat(platform: PlatformStorage): void {
  open.set(platform, createTemporary(platform, true))
}

/** The temporary chat is open no longer; its storage is the caller's to keep or drop. The next one starts empty. */
export function endTemporary(platform: PlatformStorage): TemporaryStorage | undefined {
  const storage = open.get(platform)
  open.delete(platform)
  return storage
}

/** Whether it still is the open temporary chat's. */
export const isOpen = (storage: PlatformStorage, platform: PlatformStorage): boolean =>
  open.get(platform) === storage

/** Whether it is of a temporary chat that was left. */
export const isLeft = (storage: PlatformStorage): boolean => fates.get(storage)?.left === true

const now = (storage: PlatformStorage): PlatformStorage => fates.get(storage)?.keptIn ?? storage

/** One chat's draft, quotes or files: the key they have, and where. */
export interface Box {
  key: string
  storage: PlatformStorage
}

/** Whether both are the same chat's: a kept chat's went to the platform's storage. */
export const sameBox = (a: Box, b: Box): boolean => a.key === b.key && now(a.storage) === now(b.storage)

/** Whether `storage` began with what `from` held for a new chat. */
export const wasTakenFrom = (storage: PlatformStorage, from: PlatformStorage): boolean =>
  fates.get(storage)?.takenFrom === from

/** Where a message box keeps its draft, quotes and files: the platform's storage, or memory for a temporary chat. */
export function useComposerStorage(temporary: boolean): PlatformStorage {
  const { storage } = usePlatform()
  return temporary ? temporaryStorage(storage) : storage
}
