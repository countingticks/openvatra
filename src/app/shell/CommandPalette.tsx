// The Ctrl+K palette: one search box over chats, actions, the open chat's models and Settings. Rows come from here
// and from screens through the command registry; choosing one closes the palette first, then runs it.
import { useEffect, useId, useRef, useState } from 'react'
import { CheckIcon } from 'lucide-react'
import { useListChatsQuery, useListProjectsQuery, type ChatItem } from '@app/core/generated'
import { useAppDispatch, useAppSelector } from '@app/store/hooks'
import {
  navigated,
  paletteClosed,
  selectPaletteOpen,
  settingsOpened,
  settingsSections,
  sidebarToggled
} from '@app/store/uiSlice'
import { selectSettings, settingsChanged } from '@app/store/settingsSlice'
import type { Settings } from '@shared/settings'
import { useCommands } from '@app/ui/commands'
import {
  Combobox,
  ComboboxEmpty,
  ComboboxGroup,
  ComboboxGroupLabel,
  ComboboxInput,
  ComboboxItem,
  ComboboxList
} from '@app/ui/combobox'
import { Dialog, DialogContent } from '@app/ui/dialog'
import { shortcutLabel } from '@app/ui/Hint'
import { cn } from 'cn'

/** How long typing pauses before core is asked to search, and how many chats the palette lists. */
const searchDelayMs = 200
const chatLimit = 8

const groupNames = ['Chats', 'Actions', 'Models', 'Settings'] as const
type GroupName = (typeof groupNames)[number]

interface Row {
  key: string
  group: GroupName
  label: string
  shortcut?: string
  /** A quiet word where the shortcut would be. */
  note?: string
  /** Why it can't run now, or null. */
  disabled: string | null
  current?: boolean
  run(): void
}

const themes: { value: Settings['theme']; label: string }[] = [
  { value: 'light', label: 'Theme: Light' },
  { value: 'dark', label: 'Theme: Dark' },
  { value: 'system', label: 'Theme: System' }
]

function matches(label: string, query: string): boolean {
  return label.toLowerCase().includes(query.toLowerCase())
}

export function CommandPalette(): React.JSX.Element {
  const open = useAppSelector(selectPaletteOpen)
  const dispatch = useAppDispatch()
  // A chosen row waits here until the dialog has closed and focus is back, so what it does with focus sticks.
  const pending = useRef<(() => void) | null>(null)
  const opener = useRef<Element | null>(null)

  function choose(row: Row): void {
    if (row.disabled !== null) return
    // The row already marked current has nothing to do but close.
    pending.current = row.current ? null : () => row.run()
    dispatch(paletteClosed())
  }

  return (
    <Dialog open={open} onOpenChange={(next) => !next && dispatch(paletteClosed())}>
      <DialogContent
        showCloseButton={false}
        aria-label="Command palette"
        data-command-palette=""
        className="top-[15%] max-w-[560px] translate-y-0 gap-0 p-0 sm:max-w-[560px]"
        initialFocus={() => {
          opener.current = document.activeElement
          return true
        }}
        finalFocus={() => {
          // Base UI calls this as the dialog finishes closing. Focus goes back first, then the chosen row runs,
          // so Find's Esc returns here and an action that moves focus keeps it.
          const run = pending.current
          pending.current = null
          const back = opener.current
          if (back instanceof HTMLElement && back.isConnected) {
            back.focus()
            if (run) queueMicrotask(run)
            return false
          }
          if (run) setTimeout(run, 0)
          return true
        }}
      >
        <PaletteBody onChoose={choose} />
      </DialogContent>
    </Dialog>
  )
}

/** Mounted only while the palette is open, so every opening starts with an empty input. */
function PaletteBody({ onChoose }: { onChoose: (row: Row) => void }): React.JSX.Element {
  const dispatch = useAppDispatch()
  const theme = useAppSelector(selectSettings).theme
  const registered = useCommands()
  const [input, setInput] = useState('')
  const reasonId = useId()
  const query = input.trim()

  // The text core was last asked about, once typing paused. It only counts while it is still what is typed.
  const [asked, setAsked] = useState('')
  useEffect(() => {
    if (query.length < 2) return
    const timer = setTimeout(() => setAsked(query), searchDelayMs)
    return () => clearTimeout(timer)
  }, [query])
  const recent = useListChatsQuery({}).data?.chats
  const searching = query.length >= 2 && asked === query
  const hits = useListChatsQuery({ q: asked }, { skip: !searching }).currentData?.chats
  const projects = useListProjectsQuery().data?.projects
  const projectName = (chat: ChatItem): string | undefined =>
    projects?.find((project) => project.id === chat.projectId)?.name
  // Core matches titles and message text, so its hits are shown as they come. Until they arrive (or if the
  // request fails) the newest chats whose title contains the text stand in.
  const titled =
    searching && hits !== undefined
      ? hits
      : (recent ?? [])
          .filter((chat) => chat.archivedAt === undefined)
          .slice(0, chatLimit)
          .filter((chat) => matches(chat.title, query))
  // Core doesn't look at the names of projects: the chats of those that match come after its hits.
  const named =
    query === ''
      ? []
      : (recent ?? []).filter(
          (chat) => matches(projectName(chat) ?? '', query) && !titled.some((other) => other.id === chat.id)
        )
  const chats = [...titled, ...named].slice(0, chatLimit)

  const chatRows = chats.map((chat): Row => ({
    key: `chat:${chat.id}`,
    group: 'Chats',
    label: chat.title,
    note:
      [projectName(chat), chat.archivedAt === undefined ? undefined : 'Archived']
        .filter((part) => part !== undefined)
        .join(' · ') || undefined,
    disabled: null,
    run: () => dispatch(navigated({ tab: 'chat', chatId: chat.id }))
  }))
  const all: Row[] = [
    ...chatRows,
    {
      key: 'new-chat',
      group: 'Actions',
      label: 'New chat',
      shortcut: 'Control+N',
      disabled: null,
      run: () => dispatch(navigated({ tab: 'chat' }))
    },
    {
      key: 'new-temporary-chat',
      group: 'Actions',
      label: 'New temporary chat',
      shortcut: 'Control+Shift+N',
      disabled: null,
      run: () => dispatch(navigated({ tab: 'chat', temporary: true }))
    },
    {
      key: 'toggle-sidebar',
      group: 'Actions',
      label: 'Toggle sidebar',
      shortcut: 'Control+B',
      disabled: null,
      run: () => dispatch(sidebarToggled())
    },
    ...registered.map((command): Row => {
      return {
        key: `${command.group}:${command.id}`,
        group: command.group === 'models' ? 'Models' : 'Actions',
        label: command.label,
        shortcut: command.shortcut,
        disabled: command.disabled,
        current: command.current,
        run: () => command.run()
      }
    }),
    ...settingsSections.map((section): Row => ({
      key: `settings:${section}`,
      group: 'Settings',
      label: `Settings: ${section[0].toUpperCase()}${section.slice(1)}`,
      shortcut: section === 'general' ? 'Control+,' : undefined,
      disabled: null,
      run: () => dispatch(settingsOpened({ section }))
    })),
    ...themes.map((entry): Row => ({
      key: `theme:${entry.value}`,
      group: 'Settings',
      label: entry.label,
      disabled: null,
      current: entry.value === theme,
      run: () => dispatch(settingsChanged({ theme: entry.value }))
    }))
  ]
  // Chat rows are already chosen above (by core, or by title).
  const rows = all.filter((row) => row.group === 'Chats' || query === '' || matches(row.label, query))
  const groups = groupNames
    .map((name) => ({ name, rows: rows.filter((row) => row.group === name) }))
    .filter((group) => group.rows.length > 0)
  const ordered = groups.flatMap((group) => group.rows)

  return (
    <Combobox
      inline
      open
      // Base UI accepts 'always' (highlight on open and after every change) but types the prop as boolean.
      autoHighlight={'always' as unknown as boolean}
      filter={null}
      items={ordered}
      value={null}
      inputValue={input}
      onInputValueChange={(next, details) => {
        // Choosing a row would fill the box with its label; the box is only ever what the person typed.
        if (details.reason === 'input-change') setInput(next)
      }}
    >
      <ComboboxInput aria-label="Search commands" placeholder="Type a command or search chats…" />
      <ComboboxList aria-label="Commands" className="max-h-[360px] border-t">
        {groups.map((group) => (
          <ComboboxGroup key={group.name}>
            <ComboboxGroupLabel>{group.name}</ComboboxGroupLabel>
            {group.rows.map((row) => {
              const describedBy = row.disabled === null ? undefined : `${reasonId}-${row.key}`
              return (
                <ComboboxItem
                  key={row.key}
                  value={row}
                  aria-disabled={row.disabled === null ? undefined : true}
                  aria-describedby={describedBy}
                  onClick={() => onChoose(row)}
                  className={cn('flex-wrap', row.disabled !== null && 'opacity-50')}
                >
                  <span className="min-w-0 flex-1 truncate">{row.label}</span>
                  {row.current ? (
                    <>
                      <CheckIcon aria-hidden />
                      <span className="sr-only">Current</span>
                    </>
                  ) : null}
                  {row.note ? (
                    <span className="max-w-[40%] truncate text-xs text-muted-foreground">{row.note}</span>
                  ) : null}
                  {row.shortcut ? (
                    <span className="text-xs text-muted-foreground">{shortcutLabel(row.shortcut)}</span>
                  ) : null}
                  {row.disabled !== null ? (
                    <span id={describedBy} className="basis-full text-xs text-muted-foreground">
                      {row.disabled}
                    </span>
                  ) : null}
                </ComboboxItem>
              )
            })}
          </ComboboxGroup>
        ))}
      </ComboboxList>
      <ComboboxEmpty>No results</ComboboxEmpty>
    </Combobox>
  )
}
