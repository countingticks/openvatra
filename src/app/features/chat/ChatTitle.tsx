import { cn } from '@app/lib/utils'
import { useAppDispatch } from '@app/store/hooks'
import { navigated } from '@app/store/uiSlice'
import { Button } from '@app/ui/button'
import { TemporaryNotice } from './TemporaryNotice'
import { TitleRow } from './TitleRow'

/** The open chat's title row. */
export function ChatTitle({
  panel,
  title,
  project,
  temporary,
  toggle,
  onUnarchive
}: {
  /** The chat's id or newChatKey: whose side panel is beside it. */
  panel: string
  /** Null on a new chat: the greeting is the page's h1, so the row stays empty. */
  title: string | null
  /** The project the chat is in, or a new chat will be in; named before the title. */
  project?: { id: string; name: string }
  /** Set for a temporary chat, which says so in its title's place and can be saved. */
  temporary?: { chatId: string; onSaved(): void }
  /** The button that makes a new chat temporary, at the row's right end. */
  toggle?: React.ReactNode
  /** Set while the chat is archived: takes it out of the archive. */
  onUnarchive?(): void
}): React.JSX.Element {
  const dispatch = useAppDispatch()
  // Beside "Archived" and its button a narrow row has no room for a name one could read: the title gets it.
  const crumbRoom = onUnarchive && '@max-[300px]/title:hidden'
  return (
    <TitleRow panel={panel}>
      {project && (
        <>
          {/* The row is part of the title bar's drag region, where Windows would take the click. */}
          <button
            type="button"
            aria-label={`Project ${project.name}`}
            title={project.name}
            onClick={() => dispatch(navigated({ tab: 'chat', projectId: project.id }))}
            className={cn(
              '-ml-1.5 min-w-0 truncate rounded-sm px-1.5 py-0.5 text-sm text-muted-foreground outline-hidden hover:bg-accent hover:text-foreground focus-visible:bg-focus-fill focus-visible:text-foreground [-webkit-app-region:no-drag]',
              onUnarchive ? 'max-w-[30%]' : 'max-w-[45%]',
              crumbRoom
            )}
          >
            {project.name}
          </button>
          {title !== null && (
            <span aria-hidden className={cn('mx-1.5 shrink-0 text-sm text-muted-foreground', crumbRoom)}>
              /
            </span>
          )}
        </>
      )}
      {/* The title gives way first, so that a short project's name stays whole. */}
      {temporary ? (
        <>
          <h1 className="shrink-0 text-sm font-medium">Temporary chat</h1>
          <TemporaryNotice chatId={temporary.chatId} onSaved={temporary.onSaved} />
        </>
      ) : (
        title !== null && <h1 className="min-w-20 shrink-[999] truncate text-sm font-medium">{title}</h1>
      )}
      {onUnarchive && (
        <>
          <span className="ml-2 shrink-0 text-xs text-muted-foreground">Archived</span>
          {/* The row is part of the title bar's drag region, where Windows would take the click. */}
          <Button
            variant="ghost"
            size="xs"
            className="ml-1 [-webkit-app-region:no-drag]"
            onClick={onUnarchive}
          >
            Unarchive
          </Button>
        </>
      )}
      {toggle}
    </TitleRow>
  )
}
