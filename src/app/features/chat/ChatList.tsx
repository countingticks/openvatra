import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import { flushSync } from 'react-dom'
import { Plus, Search } from 'lucide-react'
import { isCoreUnavailable } from '@app/core/baseQuery'
import {
  useListChatsQuery,
  useListProjectsQuery,
  useUpdateChatMutation,
  type ChatItem
} from '@app/core/generated'
import { useAppDispatch, useAppSelector } from '@app/store/hooks'
import { navigated, selectRoute } from '@app/store/uiSlice'
import { usePlatform } from '@app/platform/usePlatform'
import { ChatGroupHeader } from './ChatGroupHeader'
import {
  chatGroupIds,
  groupSidebar,
  holdsChat,
  maxBranchDepth,
  parseIds,
  type ChatGroup,
  type ChatGroupId,
  type ChatNode
} from './chatGroups'
import { ChatRow } from './ChatRow'
import { NewProjectDialog } from './NewProjectDialog'
import { ProjectSection } from './ProjectSection'
import { ShowMore } from './ShowMore'
import { Hint } from '@app/ui/Hint'
import { sidebarIconButton } from '@app/ui/sidebarStyles'
import { useLocalDay } from './useLocalDay'

const searchDelayMs = 200
// A group draws this many trees, and this many more per "Show more": thousands of rows with a menu each freeze the window.
const shownAtFirst = 100
const shownPerPress = 200
const foldedKey = 'chat.groups.folded'
// Archived is folded until opened, so its fold can't live in the list of folded groups: none stored would mean open.
const archivedOpenKey = 'chat.groups.archivedOpen'
const collapsedKey = 'chat.branches.collapsed'
// Projects are folded until opened, so the open ones are stored: none stored means all folded.
const openProjectsKey = 'chat.projects.open'

function loadFolded(raw: string | null): ChatGroupId[] {
  const ids = parseIds(raw)
  return chatGroupIds.filter((id) => id !== 'archived' && ids.includes(id))
}

/**
 * The sidebar's projects and its other chats, newest first (kept current by registerProjects and registerChatList), or
 * the hits of a search.
 */
export function ChatList(): React.JSX.Element {
  const [searching, setSearching] = useState(false)
  const [typed, setTyped] = useState('')
  // The query core is asked: the typed text, once typing paused.
  const [query, setQuery] = useState('')
  const { storage } = usePlatform()
  const [folded, setFolded] = useState(() => loadFolded(storage.get(foldedKey)))
  const [archivedOpen, setArchivedOpen] = useState(() => storage.get(archivedOpenKey) === 'true')
  const [collapsed, setCollapsed] = useState(() => parseIds(storage.get(collapsedKey)))
  const [openProjects, setOpenProjects] = useState(() => parseIds(storage.get(openProjectsKey)))
  // How many trees the groups that drew more than the first ones show. Not stored.
  const [limits, setLimits] = useState<Partial<Record<ChatGroupId, number>>>({})
  // The chat New project… was chosen for; kept while the dialog closes.
  const [newProjectFor, setNewProjectFor] = useState<ChatItem | null>(null)
  const [naming, setNaming] = useState(false)
  const [updateChat] = useUpdateChatMutation()
  const now = useLocalDay()
  const listId = useId()
  // Both sections: a chat can move from one to the other.
  const sections = useRef<HTMLDivElement>(null)
  const searchButton = useRef<HTMLButtonElement>(null)
  const field = useRef<HTMLInputElement>(null)
  const q = query.trim()
  const all = useListChatsQuery({})
  const hits = useListChatsQuery({ q }, { skip: q === '' })
  const { data, isError } = q === '' ? all : hits
  const route = useAppSelector(selectRoute)
  const dispatch = useAppDispatch()
  const openChat = route.tab === 'chat' ? route.chatId : undefined
  const inProject = route.tab === 'chat' && !route.chatId ? route : undefined
  const projects = useListProjectsQuery()
  // The rows wait for both lists, so no chat is drawn in a date group first and then moves under its project. Without
  // the projects, every chat stands in its group.
  const answered = [all, projects].every((list) => list.data !== undefined || !list.isFetching)
  const sidebar = answered
    ? groupSidebar(all.data?.chats ?? [], projects.data?.projects ?? [], now)
    : undefined

  // Core's search doesn't look at the names of projects, so the chats of those that match are added after its hits.
  const projectName = (chat: ChatItem): string | undefined =>
    projects.data?.projects.find((project) => project.id === chat.projectId)?.name
  const typedName = q.toLowerCase()
  const found =
    q === '' || data === undefined
      ? []
      : [
          // Events don't reach the cached hits: the full list says what a chat is now.
          ...data.chats.map((hit) => ({
            chat: all.data?.chats.find((item) => item.id === hit.id) ?? hit,
            snippet: hit.snippet
          })),
          ...(all.data?.chats ?? [])
            .filter(
              (chat) =>
                projectName(chat)?.toLowerCase().includes(typedName) &&
                !data.chats.some((hit) => hit.id === chat.id)
            )
            .map((chat) => ({ chat, snippet: undefined }))
        ]

  // The row a request may move to another group, and which rows take the focus in its place: those after it, then
  // those before it from the nearest.
  const moving = useRef<{ row: HTMLElement; heirs: string[] } | null>(null)

  const drawnRows = (): HTMLElement[] =>
    Array.from(sections.current?.querySelectorAll<HTMLElement>('[data-chat-row]') ?? [])

  function move(id: string | null, alone = false): void {
    const rows = drawnRows()
    const index = rows.findIndex((row) => row.dataset.chatRow === id)
    const row = rows[index]
    if (row === undefined) {
      moving.current = null
      return
    }
    // Branches that go with it can't take its place.
    const own = alone ? undefined : row.closest('li')
    const others = [...rows.slice(index + 1), ...rows.slice(0, index).reverse()]
    moving.current = {
      row,
      heirs: others.filter((other) => !own?.contains(other)).map((other) => other.dataset.chatRow!)
    }
  }

  function storeOpenProjects(ids: string[]): void {
    setOpenProjects(ids)
    storage.set(openProjectsKey, ids.length === 0 ? null : JSON.stringify(ids))
  }

  function unfold(projectId: string): void {
    if (!openProjects.includes(projectId)) storeOpenProjects([...openProjects, projectId])
  }

  function toggleProject(projectId: string): void {
    const next = openProjects.includes(projectId)
      ? openProjects.filter((id) => id !== projectId)
      : [...openProjects, projectId]
    const known = new Set(projects.data?.projects.map((project) => project.id))
    storeOpenProjects(next.filter((id) => known.has(id)))
  }

  function newProject(chat: ChatItem): void {
    setNewProjectFor(chat)
    setNaming(true)
  }

  function moveToNewProject(projectId: string): void {
    if (newProjectFor === null) return
    move(newProjectFor.id, true)
    unfold(projectId)
    updateChat({ id: newProjectFor.id, body: { projectId } })
      .unwrap()
      .catch((error: unknown) => {
        move(null)
        console.error('Could not move the chat to the project', error)
      })
  }

  // A row in another group is drawn anew, which drops the focus it had. Checked once it is gone, not in move(): the
  // menu may not have given the focus back by then.
  useLayoutEffect(() => {
    const moved = moving.current
    if (moved === null || moved.row.isConnected) return
    moving.current = null
    if (document.activeElement !== document.body) return
    const rows = drawnRows()
    const heir = moved.heirs
      .map((id) => rows.find((row) => row.dataset.chatRow === id))
      .find((row) => row !== undefined)
    ;(heir ?? searchButton.current)?.focus({ preventScroll: true })
  })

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

  function showMore(group: ChatGroup): void {
    const limit = limits[group.id] ?? shownAtFirst
    // The open chat's tree may be drawn already.
    const next = group.families.find((node, i) => i >= limit && !holdsChat(node, openChat))
    flushSync(() => setLimits({ ...limits, [group.id]: limit + shownPerPress }))
    // The button that had the focus may be gone: it goes to the first of the new rows.
    drawnRows()
      .find((row) => row.dataset.chatRow === next?.chat.id)
      ?.focus()
  }

  function toggleGroup(id: ChatGroupId): void {
    setLimits({ ...limits, [id]: undefined })
    if (id === 'archived') {
      setArchivedOpen(!archivedOpen)
      storage.set(archivedOpenKey, archivedOpen ? null : 'true')
      return
    }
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
        onMove={move}
        onUnfold={unfold}
        onNewProject={newProject}
        branches={
          shown.length > 0 ? shown.map((branch) => renderNode(branch, depth + 1, pathOnly)) : undefined
        }
      />
    )
  }

  return (
    <div ref={sections}>
      {!searching && (
        <ProjectSection
          projects={sidebar?.projects}
          failed={projects.data === undefined && projects.isError && !isCoreUnavailable(projects.error)}
          page={inProject?.newChat ? undefined : inProject?.projectId}
          held={inProject?.projectId ?? all.data?.chats.find((chat) => chat.id === openChat)?.projectId}
          openChat={openChat}
          open={openProjects}
          onToggle={toggleProject}
          renderNode={renderNode}
        />
      )}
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
                className={sidebarIconButton}
              >
                <Search aria-hidden className="size-3.5" />
              </button>
            </Hint>
            <Hint label="New chat" side="bottom">
              <button
                type="button"
                aria-label="New chat"
                onClick={() => dispatch(navigated({ tab: 'chat' }))}
                className={sidebarIconButton}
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
            className="mx-2 mb-1.5 rounded-sm bg-background px-2.5 py-1.5 text-[13px] text-foreground ring-1 ring-sidebar-border outline-none"
          />
        )}
        {isError ? (
          <p className="px-2.5 py-1.5 text-[13px] text-muted-foreground">Chats couldn&apos;t be loaded</p>
        ) : data === undefined ? null : (q === '' ? data.chats : found).length === 0 ? (
          <p className="px-2.5 py-1.5 text-[13px] text-muted-foreground">
            {q === '' ? 'No chats yet' : 'No chats found'}
          </p>
        ) : q !== '' ? (
          <ul aria-labelledby="chats-heading" className="flex flex-col gap-0.5">
            {found.map(({ chat, snippet }) => (
              <ChatRow
                key={chat.id}
                chat={chat}
                current={chat.id === openChat}
                snippet={snippet}
                project={projectName(chat)}
                onUnfold={unfold}
                onNewProject={newProject}
              />
            ))}
          </ul>
        ) : sidebar === undefined || sidebar.groups.length === 0 ? null : ( // Loading, or every chat is in a project.
          <ul aria-labelledby="chats-heading" className="flex flex-col gap-0.5">
            {sidebar.groups.map((group) => {
              const isFolded = group.id === 'archived' ? !archivedOpen : folded.includes(group.id)
              // A folded group keeps only the path from a source to the open chat; an open one its first trees, and
              // the open chat's further down.
              const limit = isFolded ? 0 : (limits[group.id] ?? shownAtFirst)
              const rows = group.families.filter((node, i) => i < limit || holdsChat(node, openChat))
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
                      {!isFolded && rows.length < group.families.length && (
                        <ShowMore key="more" onPress={() => showMore(group)} />
                      )}
                    </ul>
                  )}
                </li>
              )
            })}
          </ul>
        )}
      </section>
      <NewProjectDialog
        open={naming}
        onOpenChange={setNaming}
        onCreated={(project) => moveToNewProject(project.id)}
      />
    </div>
  )
}
