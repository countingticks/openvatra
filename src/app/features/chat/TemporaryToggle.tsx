import { MessageCircleDashed } from 'lucide-react'
import { cn } from '@app/lib/utils'
import { Hint } from '@app/ui/Hint'
import { iconButton } from '@app/ui/iconButton'

/** Makes the empty new chat a temporary one, or an ordinary one again. */
export function TemporaryToggle({
  on,
  disabled,
  onChange
}: {
  on: boolean
  /** The first message is on its way: what it makes is decided. */
  disabled: boolean
  onChange(on: boolean): void
}): React.JSX.Element {
  return (
    <Hint label="Temporary chat" side="bottom">
      <button
        type="button"
        aria-label="Temporary chat"
        aria-pressed={on}
        disabled={disabled}
        onClick={() => onChange(!on)}
        className={cn(iconButton, 'ml-auto shrink-0', on && 'bg-accent text-foreground')}
      >
        <MessageCircleDashed aria-hidden className="size-[18px]" />
      </button>
    </Hint>
  )
}
