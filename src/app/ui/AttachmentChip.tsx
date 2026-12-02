import { FileText, LoaderCircle, X } from 'lucide-react'
import { formatFileSize } from '@app/lib/formatFileSize'
import { formatTokens } from '@app/lib/formatTokens'
import { cn } from '@app/lib/utils'
import { Hint } from '@app/ui/Hint'

interface AttachmentChipProps {
  name: string
  size: number
  /** Shown as "· 3.1k tokens" when set. */
  tokens?: number
  status: 'uploading' | 'done' | 'error'
  /** status 'error': shown instead of the size line. */
  error?: string
  onRemove?(): void
  /** The name becomes a button. */
  onOpen?(): void
}

/** One attached file: icon, name, size and tokens (or why it failed), a spinner while it uploads. */
export function AttachmentChip({
  name,
  size,
  tokens,
  status,
  error,
  onRemove,
  onOpen
}: AttachmentChipProps): React.JSX.Element {
  const failed = status === 'error'
  const nameClass = 'block truncate text-left text-sm font-medium leading-4'
  return (
    <div
      className={cn(
        'flex max-w-[240px] items-center gap-2 rounded-lg border bg-background py-1.5 pr-1.5 pl-2',
        failed && 'border-destructive'
      )}
    >
      {status === 'uploading' ? (
        <LoaderCircle
          role="status"
          aria-label={`Uploading ${name}`}
          className="size-4 shrink-0 text-muted-foreground motion-safe:animate-spin"
        />
      ) : (
        <FileText aria-hidden className="size-4 shrink-0 text-muted-foreground" />
      )}
      <div className="flex min-w-0 flex-1 flex-col gap-0.5">
        {onOpen ? (
          <button
            type="button"
            title={name}
            aria-label={`Preview ${name}`}
            onClick={onOpen}
            className={cn(
              nameClass,
              'rounded-sm outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring'
            )}
          >
            {name}
          </button>
        ) : (
          <span title={name} className={nameClass}>
            {name}
          </span>
        )}
        <span className={cn('text-xs leading-4', failed ? 'text-destructive' : 'text-muted-foreground')}>
          {failed
            ? error
            : `${formatFileSize(size)}${tokens === undefined ? '' : ` · ${formatTokens(tokens)} tokens`}`}
        </span>
      </div>
      {onRemove && (
        <Hint label="Remove">
          <button
            type="button"
            aria-label={`Remove ${name}`}
            onClick={onRemove}
            className="grid size-5 shrink-0 place-items-center rounded-md text-muted-foreground outline-none hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
          >
            <X aria-hidden className="size-3.5" />
          </button>
        </Hint>
      )}
    </div>
  )
}
