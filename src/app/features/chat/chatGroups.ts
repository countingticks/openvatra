import type { ChatItem } from '@app/core/generated'

export type ChatGroupId = 'today' | 'week' | 'older'
export const chatGroupIds: readonly ChatGroupId[] = ['today', 'week', 'older']

/** A chat that is not a branch (or whose source is gone) and every chat branched from it, directly or not. */
export interface ChatFamily {
  chat: ChatItem
  branches: ChatItem[]
}

export interface ChatGroup {
  id: ChatGroupId
  label: string
  families: ChatFamily[]
}

const labels: Record<ChatGroupId, string> = { today: 'Today', week: 'Previous 7 days', older: 'Older' }

/**
 * Splits the list into families by updatedAt in local time (a family's time is its newest member's); empty groups
 * left out; families and branches keep the input order. Calendar days, not 24 h blocks, so a DST change moves no
 * chat.
 */
export function groupChats(chats: readonly ChatItem[], now: number): ChatGroup[] {
  const d = new Date(now)
  const startOfToday = new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()
  const startOfWeek = new Date(d.getFullYear(), d.getMonth(), d.getDate() - 7).getTime()
  const byId = new Map(chats.map((chat) => [chat.id, chat]))

  // Follows branchedFrom while the source is in the list; a chat met twice (a loop) is its own top.
  const topOf = (chat: ChatItem): ChatItem => {
    const seen = new Set<string>()
    let current = chat
    for (;;) {
      seen.add(current.id)
      const source = current.branchedFrom?.chatId
      const next = source === undefined ? undefined : byId.get(source)
      if (next === undefined) return current
      if (seen.has(next.id)) return next
      current = next
    }
  }

  const families = new Map<string, ChatFamily & { newest: number }>()
  for (const chat of chats) {
    const top = topOf(chat)
    let family = families.get(top.id)
    if (family === undefined) {
      family = { chat: top, branches: [], newest: top.updatedAt }
      families.set(top.id, family)
    }
    if (chat !== top) family.branches.push(chat)
    family.newest = Math.max(family.newest, chat.updatedAt)
  }

  const buckets: Record<ChatGroupId, ChatFamily[]> = { today: [], week: [], older: [] }
  for (const { newest, ...family } of families.values()) {
    const id: ChatGroupId = newest >= startOfToday ? 'today' : newest >= startOfWeek ? 'week' : 'older'
    buckets[id].push(family)
  }
  return chatGroupIds
    .filter((id) => buckets[id].length > 0)
    .map((id) => ({ id, label: labels[id], families: buckets[id] }))
}

/** Unix ms of the next local midnight after `now`. */
export function nextLocalMidnight(now: number): number {
  const d = new Date(now)
  return new Date(d.getFullYear(), d.getMonth(), d.getDate() + 1).getTime()
}
