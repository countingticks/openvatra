import { cn } from '@app/lib/utils'
import { commandReason, slashOptionId, type SlashCommand } from './slashCommands'

/** The commands matching what follows a `/` in the message box, above it. The box keeps the focus. */
export function SlashMenu({
  id,
  commands,
  active,
  args,
  onPick
}: {
  id: string
  commands: SlashCommand[]
  active: number
  /** What follows the name in the draft; null while only the name is typed. */
  args: string | null
  onPick(command: SlashCommand): void
}): React.JSX.Element {
  return (
    <div
      id={id}
      role="listbox"
      aria-label="Commands"
      className="absolute inset-x-0 bottom-full mb-2 flex flex-col rounded-xl border bg-popover p-1 text-popover-foreground shadow-md"
    >
      {commands.map((command, index) => {
        const reason = commandReason(command, args)
        return (
          // Keys belong to the textbox (aria-activedescendant); a row only takes mouse picks.
          // eslint-disable-next-line jsx-a11y/click-events-have-key-events
          <div
            key={command.name}
            id={slashOptionId(id, index)}
            role="option"
            aria-selected={index === active}
            aria-disabled={reason !== null || undefined}
            tabIndex={-1}
            // A click must not take the focus from the box.
            onMouseDown={(event) => event.preventDefault()}
            onClick={() => {
              if (reason === null) onPick(command)
            }}
            className={cn(
              'flex items-baseline gap-3 rounded-lg px-2.5 py-1.5 text-sm',
              index === active && 'bg-accent',
              reason !== null && 'opacity-60'
            )}
          >
            <span className="font-mono">/{command.name}</span>
            {args !== null && command.hint && (
              <span className="font-mono text-muted-foreground">{command.hint}</span>
            )}
            <span className="text-muted-foreground">{reason ?? command.description}</span>
          </div>
        )
      })}
    </div>
  )
}
