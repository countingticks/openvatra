import { ChevronRight } from 'lucide-react'
import { useId, useState } from 'react'
import { formatTokens } from '@app/lib/formatTokens'
import { cn } from '@app/lib/utils'
import { Markdown } from '@app/ui/Markdown'

/** Where earlier messages were summarised, with what it saved; opens to the summary the model reads instead. */
export function SummaryLine({
  text,
  focus,
  tokensBefore,
  tokensAfter
}: {
  text: string
  /** What the summary was asked to focus on. */
  focus: string | null
  tokensBefore: number | null
  tokensAfter: number | null
}): React.JSX.Element {
  const [open, setOpen] = useState(false)
  const id = useId()
  const saved =
    tokensBefore !== null && tokensAfter !== null
      ? ` · ${formatTokens(tokensBefore)} → ${formatTokens(tokensAfter)} tokens`
      : ''
  return (
    <div>
      <div className="flex items-center gap-3 text-xs text-muted-foreground">
        <span className="h-px flex-1 bg-border" />
        <button
          type="button"
          aria-expanded={open}
          aria-controls={id}
          onClick={() => setOpen((was) => !was)}
          className="inline-flex items-center gap-1 rounded-md hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
        >
          <ChevronRight aria-hidden className={cn('size-3.5 transition-transform', open && 'rotate-90')} />
          {`Earlier messages summarised${saved}`}
        </button>
        <span className="h-px flex-1 bg-border" />
      </div>
      {open && (
        <div id={id} className="mt-3 border-l-2 pl-3 text-sm text-muted-foreground">
          {focus !== null && <p className="mb-2 text-xs">{`Focus: ${focus}`}</p>}
          <Markdown text={text} />
        </div>
      )}
    </div>
  )
}
