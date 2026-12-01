import { cn } from '@app/lib/utils'
import { slashOptionId, type SlashCommand } from './slashCommands'

/** The commands matching what follows a `/` in the message box, above it. The box keeps the focus. */
export function SlashMenu({
  id,
  commands,
  active,
  onPick
}: {
  id: string
  commands: SlashCommand[]
  active: number
  onPick(command: SlashCommand): void
}): React.JSX.Element {
  return (
    <div
      id={id}
      role="listbox"
      aria-label="Commands"
      className="absolute inset-x-0 bottom-full mb-2 flex flex-col rounded-xl border bg-popover p-1 text-popover-foreground shadow-md"
    >
      {commands.map((command, index) => (
        // Keys belong to the textbox (aria-activedescendant); a row only takes mouse picks.
        // eslint-disable-next-line jsx-a11y/click-events-have-key-events
        <div
          key={command.name}
          id={slashOptionId(id, index)}
          role="option"
          aria-selected={index === active}
          aria-disabled={command.disabled !== null || undefined}
          tabIndex={-1}
          // A click must not take the focus from the box.
          onMouseDown={(event) => event.preventDefault()}
          onClick={() => {
            if (command.disabled === null) onPick(command)
          }}
          className={cn(
            'flex items-baseline gap-3 rounded-lg px-2.5 py-1.5 text-sm',
            index === active && 'bg-accent',
            command.disabled !== null && 'opacity-60'
          )}
        >
          <span className="font-mono">/{command.name}</span>
          <span className="text-muted-foreground">{command.disabled ?? command.description}</span>
        </div>
      ))}
    </div>
  )
}
