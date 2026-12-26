import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import type { PromptItem } from '@app/core/generated'
import { cn } from '@app/lib/utils'
import { commandReason, slashOptionId, type SlashCommand } from './slashCommands'

export type SlashRow =
  { kind: 'command'; command: SlashCommand } | { kind: 'prompt'; prompt: PromptItem } | { kind: 'new' }

const maxHeight = 278
/** The title row's height (h-10), which the menu stays under. */
const titleRow = 40

/** The commands and prompts matching what follows a `/` in the message box, above it. The box keeps the focus. */
export function SlashMenu({
  id,
  rows,
  active,
  args,
  onPick
}: {
  id: string
  rows: SlashRow[]
  active: number
  /** What follows the name in the draft; null while only the name is typed. */
  args: string | null
  onPick(row: SlashRow): void
}): React.JSX.Element {
  const list = useRef<HTMLDivElement>(null)
  const [height, setHeight] = useState(maxHeight)
  useLayoutEffect(() => {
    const measure = (): void => {
      // The menu's bottom stays put above the message box, whatever its height. 0: nothing can be measured.
      const bottom = list.current?.getBoundingClientRect().bottom ?? 0
      setHeight(bottom === 0 ? maxHeight : Math.max(0, Math.min(maxHeight, bottom - titleRow)))
    }
    measure()
    window.addEventListener('resize', measure)
    return () => window.removeEventListener('resize', measure)
  }, [])

  useEffect(() => {
    list.current?.children[active]?.scrollIntoView?.({ block: 'nearest' })
  }, [active, rows.length, height])

  return (
    <div
      ref={list}
      id={id}
      role="listbox"
      aria-label="Commands and prompts"
      style={{ maxHeight: height }}
      className="absolute inset-x-0 bottom-full z-10 mb-2 flex flex-col overflow-y-auto rounded-xl border bg-popover p-1 text-popover-foreground shadow-md"
    >
      {rows.map((row, index) => {
        const reason = row.kind === 'command' ? commandReason(row.command, args) : null
        const name =
          row.kind === 'command' ? row.command.name : row.kind === 'prompt' ? row.prompt.name : null
        const hint = row.kind === 'command' ? row.command.hint : row.kind === 'prompt' ? '[text]' : undefined
        const description =
          row.kind === 'command'
            ? (reason ?? row.command.description)
            : row.kind === 'prompt'
              ? row.prompt.description
              : 'Save a text you use often'
        return (
          // Keys belong to the textbox (aria-activedescendant); a row only takes mouse picks.
          // eslint-disable-next-line jsx-a11y/click-events-have-key-events
          <div
            key={`${row.kind}:${name}`}
            id={slashOptionId(id, index)}
            role="option"
            aria-selected={index === active}
            aria-disabled={reason !== null || undefined}
            tabIndex={-1}
            // A click must not take the focus from the box.
            onMouseDown={(event) => event.preventDefault()}
            onClick={() => {
              if (reason === null) onPick(row)
            }}
            className={cn(
              'flex items-baseline gap-3 rounded-lg px-2.5 py-1.5 text-sm',
              index === active && 'bg-focus-fill',
              reason !== null && 'opacity-60'
            )}
          >
            {name === null ? (
              <span className="shrink-0">New prompt…</span>
            ) : (
              <span title={`/${name}`} className="max-w-[60%] shrink-0 truncate font-mono">
                /{name}
              </span>
            )}
            {args !== null && hint && (
              <span className="shrink-0 font-mono text-muted-foreground">{hint}</span>
            )}
            <span className="min-w-0 truncate text-muted-foreground">{description}</span>
          </div>
        )
      })}
    </div>
  )
}
