import { Fragment, useEffect, useId, useRef, useState } from 'react'
import {
  Archive,
  ArchiveRestore,
  ChevronRight,
  Download,
  GitBranch,
  MoreHorizontal,
  PenLine,
  Pin,
  PinOff,
  Trash2,
  type LucideIcon
} from 'lucide-react'
import {
  useBranchChatMutation,
  useDeleteChatMutation,
  useUpdateChatMutation,
  type ChatItem,
  type SnippetPart
} from '@app/core/generated'
import { cn } from '@app/lib/utils'
import { usePlatform } from '@app/platform/usePlatform'
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuTrigger
} from '@app/ui/context-menu'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger
} from '@app/ui/dropdown-menu'
import { Hint } from '@app/ui/Hint'
import { sidebarCurrent } from '@app/ui/sidebarStyles'
import { useAppDispatch } from '@app/store/hooks'
import { navigated } from '@app/store/uiSlice'
import { DeleteChatDialog } from './DeleteChatDialog'
import { MoveToProject } from './MoveToProject'
import { Snippet } from './Snippet'

interface ChatRowProps {
  chat: ChatItem
  current: boolean
  /** Where a search matched this chat's messages. */
  snippet?: SnippetPart[]
  /** The name of a search hit's project, on a line of its own. */
  project?: string
  /** The rows of the chats branched from this one, listed under its row. */
  branches?: React.ReactNode
  /** How far a branch is indented (0 = a top-level chat); undefined for a search hit, which has no gutter. */
  depth?: number
  /** Whether the branches are listed; undefined when this chat has none (no chevron). */
  expanded?: boolean
  onToggleBranches?(): void
  /**
   * The chat's id before a request that may move or remove its row; null when the request failed. `alone`: the chats
   * branched from it stay where they are.
   */
  onMove?(id: string | null, alone?: boolean): void
  /** The chat goes into this project, which the sidebar unfolds. */
  onUnfold?(projectId: string): void
  /** Opens New project for this chat; the row does the move once the dialog has closed. */
  onNewProject?(chat: ChatItem): void
}

/** A change that moves the chat to another group, and what the log says when core refuses it. */
interface Filing {
  body: { pinned: boolean } | { archived: boolean } | { projectId: string }
  failure: string
}

/** The place of Move to project among the actions: a submenu, not an action of its own. */
const moveEntry = 'move'

interface Action {
  label: string
  icon: LucideIcon
  run(): void
  destructive?: boolean
}

/** One chat in the sidebar: opens it, shows whether it is answering or was cut off, and holds its actions. */
export function ChatRow({
  chat,
  current,
  snippet,
  project,
  branches,
  depth,
  expanded,
  onToggleBranches,
  onMove,
  onUnfold,
  onNewProject
}: ChatRowProps): React.JSX.Element {
  const dispatch = useAppDispatch()
  const platform = usePlatform()
  const [updateChat] = useUpdateChatMutation()
  const [deleteChat] = useDeleteChatMutation()
  const [branchChat] = useBranchChatMutation()
  const [editing, setEditing] = useState(false)
  // The title being saved, over the one it replaces: shown until the list has the new one, or put back on failure.
  const [saving, setSaving] = useState<{ title: string; over: string } | null>(null)
  const [confirmingDelete, setConfirmingDelete] = useState(false)
  // What the chosen menu item does once the menu has closed and given the focus back.
  const [next, setNext] = useState<'rename' | 'newProject' | Filing | null>(null)
  const branchesId = useId()
  const rowButton = useRef<HTMLButtonElement>(null)
  const input = useRef<HTMLInputElement>(null)
  // The rename ended by Enter or Esc rather than by leaving the field: focus goes back to the row.
  const refocusRow = useRef(false)
  const state = chat.activeRun?.state
  // The text starts 24px in, plus 12px per branch level: the chevron sits in that gutter.
  const gutter = depth === undefined ? undefined : 24 + 12 * depth
  const title = saving !== null && saving.over === chat.title ? saving.title : chat.title

  useEffect(() => {
    if (editing) {
      input.current?.focus()
      input.current?.select()
    } else if (refocusRow.current) {
      refocusRow.current = false
      rowButton.current?.focus()
    }
  }, [editing])

  function finishRename(save: boolean, viaKey: boolean): void {
    if (!editing) return
    const text = input.current?.value.trim() ?? ''
    refocusRow.current = viaKey
    setEditing(false)
    if (!save || text === '' || text === title) return
    setSaving({ title: text, over: chat.title })
    updateChat({ id: chat.id, body: { title: text } })
      .unwrap()
      .catch((error: unknown) => {
        setSaving(null)
        console.error('Could not rename the chat', error)
      })
  }

  function branch(): void {
    branchChat({ id: chat.id, body: {} })
      .unwrap()
      .then((result) => dispatch(navigated({ tab: 'chat', chatId: result.chatId })))
      .catch((error: unknown) => {
        console.error('Could not branch the chat', error)
      })
  }

  function file({ body, failure }: Filing): void {
    onMove?.(chat.id, 'projectId' in body)
    if ('projectId' in body && body.projectId !== '') onUnfold?.(body.projectId)
    updateChat({ id: chat.id, body })
      .unwrap()
      .catch((error: unknown) => {
        onMove?.(null)
        console.error(failure, error)
      })
  }

  const pinned = chat.pinnedAt !== undefined
  const archived = chat.archivedAt !== undefined
  const moveTo = (projectId: string): void =>
    setNext({ body: { projectId }, failure: 'Could not move the chat to the project' })
  const actions: (Action | typeof moveEntry)[] = [
    ...(archived
      ? []
      : [
          {
            label: pinned ? 'Unpin' : 'Pin',
            icon: pinned ? PinOff : Pin,
            run: () =>
              setNext({
                body: { pinned: !pinned },
                failure: `Could not ${pinned ? 'unpin' : 'pin'} the chat`
              })
          }
        ]),
    { label: 'Rename', icon: PenLine, run: () => setNext('rename') },
    { label: 'Branch', icon: GitBranch, run: branch },
    moveEntry,
    ...(platform.files
      ? [
          {
            label: 'Export…',
            icon: Download,
            run: () => {
              platform.files?.exportChat(chat.id).catch((error: unknown) => {
                console.error('Could not export the chat', error)
              })
            }
          }
        ]
      : []),
    {
      label: archived ? 'Unarchive' : 'Archive',
      icon: archived ? ArchiveRestore : Archive,
      run: () =>
        setNext({
          body: { archived: !archived },
          failure: `Could not ${archived ? 'unarchive' : 'archive'} the chat`
        })
    },
    { label: 'Delete', icon: Trash2, run: () => setConfirmingDelete(true), destructive: true }
  ]
  // Rename's field takes focus once the menu has closed, so the closing menu mustn't hand it back to its trigger.
  const finalFocus = next !== 'rename'
  const onMenuClosed = (open: boolean): void => {
    if (open || next === null) return
    setNext(null)
    if (next === 'rename') setEditing(true)
    else if (next === 'newProject') onNewProject?.(chat)
    else file(next)
  }

  return (
    <li>
      <ContextMenu onOpenChangeComplete={onMenuClosed}>
        <ContextMenuTrigger className="group relative flex">
          {editing ? (
            <input
              ref={input}
              aria-label="Chat title"
              maxLength={200}
              defaultValue={title}
              onKeyDown={(event) => {
                if (event.key === 'Enter') {
                  event.preventDefault()
                  finishRename(true, true)
                } else if (event.key === 'Escape') {
                  event.preventDefault()
                  event.stopPropagation()
                  finishRename(false, true)
                }
              }}
              onBlur={() => finishRename(true, false)}
              className="w-full rounded-sm bg-background px-2.5 py-1.5 text-[13px] text-foreground ring-2 ring-sidebar-ring outline-none"
            />
          ) : (
            <button
              ref={rowButton}
              type="button"
              data-chat-row={chat.id}
              title={title}
              style={gutter === undefined ? undefined : { paddingLeft: gutter }}
              aria-current={current ? 'page' : undefined}
              onClick={() => dispatch(navigated({ tab: 'chat', chatId: chat.id }))}
              className={cn(
                'flex w-full items-center gap-2 rounded-sm py-1.5 pr-8 text-left text-[13px] focus-visible:bg-focus-fill focus-visible:text-foreground focus-visible:outline-hidden',
                gutter === undefined && 'pl-2.5',
                current
                  ? sidebarCurrent
                  : 'text-muted-foreground group-hover:bg-sidebar-accent/60 group-hover:text-sidebar-foreground'
              )}
            >
              <span className="flex min-w-0 flex-1 flex-col">
                <span className="flex items-baseline gap-2">
                  <span className="min-w-0 truncate">{title}</span>
                  {/* A search hit says it is from the archive; its group says so for the other rows. On the title's
                      line, so the snippet keeps its width. */}
                  {gutter === undefined && archived && (
                    <>
                      {' '}
                      <span className="shrink-0 text-xs text-muted-foreground">Archived</span>
                    </>
                  )}
                </span>{' '}
                {project !== undefined && (
                  <>
                    <span className="truncate text-xs text-muted-foreground">{project}</span>{' '}
                  </>
                )}
                {snippet && snippet.length > 0 && (
                  <span className="truncate text-xs text-muted-foreground">
                    <Snippet parts={snippet} />
                  </span>
                )}
              </span>
              {/* Keeps "answering" and "cut off" a separate word in the button's name. */}{' '}
              {(state === 'queued' || state === 'running') && (
                <span className="grid size-3 shrink-0 place-items-center">
                  <span aria-hidden className="size-1.5 animate-pulse rounded-full bg-primary" />
                  <span className="sr-only">answering</span>
                </span>
              )}
              {state === 'interrupted' && (
                <span className="grid size-3 shrink-0 place-items-center">
                  <span aria-hidden className="size-1.5 rounded-full border border-muted-foreground" />
                  <span className="sr-only">cut off</span>
                </span>
              )}
            </button>
          )}
          {!editing && gutter !== undefined && expanded !== undefined && (
            <button
              type="button"
              aria-label={`Branches of ${title}`}
              aria-expanded={expanded}
              aria-controls={branches ? branchesId : undefined}
              onClick={onToggleBranches}
              style={{ left: gutter - 20 }}
              className="absolute top-1/2 grid size-4 -translate-y-1/2 place-items-center rounded-sm text-muted-foreground hover:text-sidebar-foreground focus-visible:bg-focus-fill focus-visible:text-foreground focus-visible:outline-hidden"
            >
              <ChevronRight
                aria-hidden
                className={cn('size-3 transition-transform duration-[160ms]', expanded && 'rotate-90')}
              />
            </button>
          )}
          {!editing && (
            <DropdownMenu onOpenChangeComplete={onMenuClosed}>
              <Hint label="Actions">
                <DropdownMenuTrigger
                  aria-label={`Actions for ${title}`}
                  className="absolute top-1/2 right-1 grid size-6 -translate-y-1/2 place-items-center rounded-sm text-muted-foreground opacity-0 group-focus-within:opacity-100 group-hover:opacity-100 hover:bg-sidebar-accent hover:text-sidebar-foreground focus-visible:bg-focus-fill focus-visible:text-foreground focus-visible:outline-hidden data-popup-open:opacity-100"
                >
                  <MoreHorizontal aria-hidden className="size-4" />
                </DropdownMenuTrigger>
              </Hint>
              <DropdownMenuContent align="start" className="w-44" finalFocus={finalFocus}>
                {actions.map((action) =>
                  action === moveEntry ? (
                    <MoveToProject
                      key={action}
                      menu="dropdown"
                      chat={chat}
                      onChoose={moveTo}
                      onNew={() => setNext('newProject')}
                    />
                  ) : (
                    <Fragment key={action.label}>
                      {action.destructive && <DropdownMenuSeparator />}
                      <DropdownMenuItem
                        variant={action.destructive ? 'destructive' : 'default'}
                        onClick={action.run}
                      >
                        <action.icon
                          aria-hidden
                          className={cn('size-3.5', !action.destructive && 'text-muted-foreground')}
                        />
                        {action.label}
                      </DropdownMenuItem>
                    </Fragment>
                  )
                )}
              </DropdownMenuContent>
            </DropdownMenu>
          )}
        </ContextMenuTrigger>
        <ContextMenuContent className="w-44" finalFocus={finalFocus}>
          {actions.map((action) =>
            action === moveEntry ? (
              <MoveToProject
                key={action}
                menu="context"
                chat={chat}
                onChoose={moveTo}
                onNew={() => setNext('newProject')}
              />
            ) : (
              <Fragment key={action.label}>
                {action.destructive && <ContextMenuSeparator />}
                <ContextMenuItem
                  variant={action.destructive ? 'destructive' : 'default'}
                  onClick={action.run}
                >
                  <action.icon
                    aria-hidden
                    className={cn('size-3.5', !action.destructive && 'text-muted-foreground')}
                  />
                  {action.label}
                </ContextMenuItem>
              </Fragment>
            )
          )}
        </ContextMenuContent>
      </ContextMenu>
      <DeleteChatDialog
        title={title}
        open={confirmingDelete}
        onOpenChange={setConfirmingDelete}
        onConfirm={() => {
          setConfirmingDelete(false)
          // Its branches stay, so they can take its place.
          onMove?.(chat.id, true)
          deleteChat({ id: chat.id })
            .unwrap()
            .catch((error: unknown) => {
              onMove?.(null)
              console.error('Could not delete the chat', error)
            })
        }}
      />
      {branches && (
        <ul id={branchesId} aria-label={`Branches of ${title}`} className="flex flex-col gap-0.5">
          {branches}
        </ul>
      )}
    </li>
  )
}
