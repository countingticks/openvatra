import { useEffect, useId, useRef, useState } from 'react'
import { Plus, Search } from 'lucide-react'
import { useListChatsQuery } from '@app/core/generated'
import { useAppDispatch, useAppSelector } from '@app/store/hooks'
import { navigated, selectRoute } from '@app/store/uiSlice'
import { usePlatform } from '@app/platform/usePlatform'
import { ChatGroupHeader } from './ChatGroupHeader'
import { chatGroupIds, groupChats, maxBranchDepth, type ChatGroupId, type ChatNode } from './chatGroups'
import { ChatRow } from './ChatRow'
import { Hint } from '@app/ui/Hint'
import { useLocalDay } from './useLocalDay'

const searchDelayMs = 200
const foldedKey = 'chat.groups.folded'
const collapsedKey = 'chat.branches.collapsed'
const iconButton =
  'grid size-6 place-items-center rounded-sm text-muted-foreground outline-none hover:bg-sidebar-accent hover:text-sidebar-foreground focus-visible:ring-2 focus-visible:ring-sidebar-ring'

function loadFolded(raw: string | null): ChatGroupId[] {
  try {
    const value: unknown = raw === null ? [] : JSON.parse(raw)
    return Array.isArray(value) ? chatGroupIds.filter((id) => value.includes(id)) : []
  } catch {
    return []
  }
}

function loadCollapsed(raw: string | null): string[] {
  try {
    const value: unknown = raw === null ? [] : JSON.parse(raw)
    return Array.isArray(value) ? value.filter((id): id is string => typeof id === 'string') : []
  } catch {
    return []
  }
}

const holdsChat = (node: ChatNode, id: string | undefined): boolean =>
  node.chat.id === id || node.branches.some((branch) => holdsChat(branch, id))

/** The sidebar's chats, newest first (kept current by registerChatList), or the hits of a search. */
export function ChatList(): React.JSX.Element {
  const [searching, setSearching] = useState(false)
  const [typed, setTyped] = useState('')
  // The query core is asked: the typed text, once typing paused.
  const [query, setQuery] = useState('')
  const { storage } = usePlatform()
  const [folded, setFolded] = useState(() => loadFolded(storage.get(foldedKey)))
  const [collapsed, setCollapsed] = useState(() => loadCollapsed(storage.get(collapsedKey)))
  const now = useLocalDay()
  const listId = useId()
  const searchButton = useRef<HTMLButtonElement>(null)
  const field = useRef<HTMLInputElement>(null)
  const q = query.trim()
  const all = useListChatsQuery({})
  const hits = useListChatsQuery({ q }, { skip: q === '' })
  const { data, isError } = q === '' ? all : hits
  const route = useAppSelector(selectRoute)
  const dispatch = useAppDispatch()
  const openChat = route.tab === 'chat' ? route.chatId : undefined

  useEffect(() => {
    const timer = setTimeout(() => setQuery(typed), searchDelayMs)
    return () => clearTimeout(timer)
  }, [typed])

  useEffect(() => {
    if (searching) field.current?.focus()
  }, [searching])

  function toggleSearch(): void {
    setSearching(!searching)
    setTyped('')
    setQuery('')
    searchButton.current?.focus()
  }

  function toggleGroup(id: ChatGroupId): void {
    const next = chatGroupIds.filter((g) => (g === id ? !folded.includes(g) : folded.includes(g)))
    setFolded(next)
    storage.set(foldedKey, next.length === 0 ? null : JSON.stringify(next))
  }

  function toggleBranches(id: string): void {
    const next = collapsed.includes(id) ? collapsed.filter((c) => c !== id) : [...collapsed, id]
    setCollapsed(next)
    const known = new Set(all.data?.chats.map((c) => c.id))
    const kept = next.filter((c) => known.has(c))
    storage.set(collapsedKey, kept.length === 0 ? null : JSON.stringify(kept))
  }

  // pathOnly: show only the branches that lead to the open chat (a folded group, or under a collapsed chat).
  function renderNode(node: ChatNode, depth: number, pathOnly: boolean): React.JSX.Element {
    const { chat } = node
    const isCollapsed = collapsed.includes(chat.id)
    const only = pathOnly || isCollapsed
    const shown = only ? node.branches.filter((branch) => holdsChat(branch, openChat)) : node.branches
    return (
      <ChatRow
        key={chat.id}
        chat={chat}
        current={chat.id === openChat}
        depth={Math.min(depth, maxBranchDepth)}
        expanded={node.branches.length > 0 ? !isCollapsed : undefined}
        onToggleBranches={() => toggleBranches(chat.id)}
        branches={
          shown.length > 0 ? shown.map((branch) => renderNode(branch, depth + 1, pathOnly)) : undefined
        }
      />
    )
  }

  return (
    <section aria-labelledby="chats-heading" className="flex flex-col">
      <div className="flex items-center justify-between pt-[18px] pr-0.5 pb-1.5 pl-2.5">
        <h2 id="chats-heading" className="text-xs font-medium text-muted-foreground">
          Chats
        </h2>
        <div className="flex items-center gap-0.5">
          <Hint label="Search chats" side="bottom">
            <button
              ref={searchButton}
              type="button"
              aria-label="Search chats"
              aria-expanded={searching}
              onClick={toggleSearch}
              className={iconButton}
            >
              <Search aria-hidden className="size-3.5" />
            </button>
          </Hint>
          <Hint label="New chat" side="bottom">
            <button
              type="button"
              aria-label="New chat"
              onClick={() => dispatch(navigated({ tab: 'chat' }))}
              className={iconButton}
            >
              <Plus aria-hidden className="size-3.5" />
            </button>
          </Hint>
        </div>
      </div>
      {searching && (
        <input
          ref={field}
          type="text"
          aria-label="Search chats"
          placeholder="Search chats"
          value={typed}
          onChange={(event) => setTyped(event.target.value)}
          onKeyDown={(event) => {
            if (event.key !== 'Escape') return
            event.preventDefault()
            event.stopPropagation()
            toggleSearch()
          }}
          className="mx-2 mb-1.5 rounded-sm bg-background px-2.5 py-1.5 text-[13px] text-foreground ring-1 ring-sidebar-border outline-none focus-visible:ring-2 focus-visible:ring-sidebar-ring"
        />
      )}
      {isError ? (
        <p className="px-2.5 py-1.5 text-[13px] text-muted-foreground">Chats couldn&apos;t be loaded</p>
      ) : data === undefined ? null : data.chats.length === 0 ? (
        <p className="px-2.5 py-1.5 text-[13px] text-muted-foreground">
          {q === '' ? 'No chats yet' : 'No chats found'}
        </p>
      ) : (
        <ul aria-labelledby="chats-heading" className="flex flex-col gap-0.5">
          {q !== ''
            ? data.chats.map((chat) => (
                <ChatRow key={chat.id} chat={chat} current={chat.id === openChat} snippet={chat.snippet} />
              ))
            : groupChats(data.chats, now).map((group) => {
                const isFolded = folded.includes(group.id)
                // A folded group keeps only the path from a source to the open chat.
                const rows = isFolded
                  ? group.families.filter((node) => holdsChat(node, openChat))
                  : group.families
                const innerId = `${listId}-${group.id}`
                return (
                  <li key={group.id}>
                    <ChatGroupHeader
                      label={group.label}
                      folded={isFolded}
                      controls={rows.length > 0 ? innerId : undefined}
                      onToggle={() => toggleGroup(group.id)}
                    />
                    {rows.length > 0 && (
                      <ul id={innerId} aria-label={group.label} className="flex flex-col gap-0.5">
                        {rows.map((node) => renderNode(node, 0, isFolded))}
                      </ul>
                    )}
                  </li>
                )
              })}
        </ul>
      )}
    </section>
  )
}
