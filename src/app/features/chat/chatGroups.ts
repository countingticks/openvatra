import type { ChatItem } from '@app/core/generated'

export type ChatGroupId = 'today' | 'week' | 'older'
export const chatGroupIds: readonly ChatGroupId[] = ['today', 'week', 'older']

/** A chat and the chats branched directly from it, each with its own branches. */
export interface ChatNode {
  chat: ChatItem
  branches: ChatNode[]
}

/** How far a branch is indented: deeper ones stay at this depth, still nested under their source. */
export const maxBranchDepth = 3

export interface ChatGroup {
  id: ChatGroupId
  label: string
  families: ChatNode[]
}

const labels: Record<ChatGroupId, string> = { today: 'Today', week: 'Previous 7 days', older: 'Older' }

/**
 * Builds the branch trees and splits them by updatedAt in local time (a tree's time is its newest member's); empty
 * groups left out; trees and siblings are newest subtree first, ties in the input order. Calendar days, not 24 h
 * blocks, so a DST change moves no chat.
 */
export function groupChats(chats: readonly ChatItem[], now: number): ChatGroup[] {
  const d = new Date(now)
  const startOfToday = new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()
  const startOfWeek = new Date(d.getFullYear(), d.getMonth(), d.getDate() - 7).getTime()
  const byId = new Map(chats.map((chat) => [chat.id, chat]))
  const parentOf = (chat: ChatItem): ChatItem | undefined => {
    const source = chat.branchedFrom?.chatId
    return source === undefined ? undefined : byId.get(source)
  }
  // A chat that reaches itself through its parents is a root, so a loop cannot hang the walk or hide a chat.
  const inLoop = (chat: ChatItem): boolean => {
    let current = parentOf(chat)
    for (let steps = 0; current !== undefined && steps <= byId.size; steps++) {
      if (current === chat) return true
      current = parentOf(current)
    }
    return false
  }

  const nodes = new Map<string, ChatNode & { newest: number }>(
    chats.map((chat) => [chat.id, { chat, branches: [], newest: chat.updatedAt }])
  )
  const roots: (ChatNode & { newest: number })[] = []
  for (const chat of chats) {
    const node = nodes.get(chat.id)
    const parent = parentOf(chat)
    if (node === undefined) continue
    if (parent === undefined || inLoop(chat)) roots.push(node)
    else nodes.get(parent.id)?.branches.push(node)
  }
  const settle = (node: ChatNode & { newest: number }): number => {
    for (const child of node.branches) node.newest = Math.max(node.newest, settle(child as typeof node))
    node.branches.sort((a, b) => (b as typeof node).newest - (a as typeof node).newest)
    return node.newest
  }
  roots.forEach(settle)
  roots.sort((a, b) => b.newest - a.newest)

  const buckets: Record<ChatGroupId, ChatNode[]> = { today: [], week: [], older: [] }
  for (const root of roots) {
    const id: ChatGroupId =
      root.newest >= startOfToday ? 'today' : root.newest >= startOfWeek ? 'week' : 'older'
    buckets[id].push(root)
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
