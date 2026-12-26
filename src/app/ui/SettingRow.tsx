import { cn } from '@app/lib/utils'
import { Label } from '@app/ui/label'

export interface RowMessage {
  text: string
  /** alert for a problem, status for an answer the user asked for */
  role: 'alert' | 'status'
  /** Its colour; muted without one. */
  tone?: 'default' | 'destructive' | 'warning'
}

interface SettingRowProps {
  label: string
  hint?: string
  /** The hint is a path: mono, selectable, breaks anywhere. */
  path?: boolean
  /** Shown in the hint's place while it is set. */
  message?: RowMessage
  /** The label's id, for controls that name themselves with aria-labelledby (dropdowns). */
  labelId?: string
  /** The control's id, for controls a <label for> can point at (switches). */
  controlId?: string
  /** On whichever of the hint and the message shows. */
  hintId?: string
  /** Under the hint, such as a progress bar. */
  below?: React.ReactNode
  /** The control, shown on the right. */
  children: React.ReactNode
}

const tones = {
  default: 'text-foreground',
  destructive: 'text-destructive',
  warning: 'text-warning'
} as const

/** One setting: its label and a one-line hint on the left, the control on the right, a divider below. */
export function SettingRow({
  label,
  hint,
  path,
  message,
  labelId,
  controlId,
  hintId,
  below,
  children
}: SettingRowProps): React.JSX.Element {
  return (
    <div className="flex min-h-[52px] items-center justify-between gap-5 border-b border-border py-2">
      <div className="flex min-w-0 flex-col">
        {controlId ? (
          <Label htmlFor={controlId} className="text-sm">
            {label}
          </Label>
        ) : (
          <span id={labelId} className="text-sm font-medium">
            {label}
          </span>
        )}
        {message ? (
          <p
            // Keyed by its text, so a new answer fades in again.
            key={message.text}
            id={hintId}
            role={message.role}
            className={cn(
              'animate-in text-[12.5px] duration-150 fade-in-0',
              message.tone ? tones[message.tone] : 'text-muted-foreground'
            )}
          >
            {message.text}
          </p>
        ) : (
          hint && (
            <p
              id={hintId}
              className={cn(
                'text-[12.5px] text-muted-foreground',
                path && 'font-mono text-xs break-all select-text'
              )}
            >
              {hint}
            </p>
          )
        )}
        {below}
      </div>
      <div className="flex shrink-0 items-center">{children}</div>
    </div>
  )
}
