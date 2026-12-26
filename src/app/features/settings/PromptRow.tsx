import { useRef } from 'react'
import { ChevronRight } from 'lucide-react'
import { DeletePrompt } from './DeletePrompt'
import { useDeletePrompt } from './useDeletePrompt'
import { Button } from '@app/ui/button'
import { Fold } from '@app/ui/Fold'
import type { PromptItem } from '@app/core/generated'

/** A saved prompt on one line; a click opens its editor. */
export function PromptRow({
  prompt,
  unsaved,
  onOpen,
  onDeleted
}: {
  prompt: PromptItem
  /** A draft of it is kept. */
  unsaved: boolean
  onOpen: () => void
  onDeleted: () => void
}): React.JSX.Element {
  const { name, description, problem } = prompt

  if (problem) return <ProblemRow prompt={prompt} unsaved={unsaved} onDeleted={onDeleted} />

  return (
    <li className="flex flex-col">
      <button
        type="button"
        data-prompt={name}
        onClick={onOpen}
        className="-mx-2.5 flex h-11 w-[calc(100%+20px)] items-center gap-2.5 rounded-md px-2.5 text-left hover:bg-hover-fill focus-visible:bg-focus-fill focus-visible:outline-hidden"
      >
        <span className="max-w-[45%] shrink-0 truncate text-[13.5px] font-medium">{name}</span>
        <span className="min-w-0 flex-1 truncate text-[12.5px] text-muted-foreground">{description}</span>
        {unsaved && <span className="shrink-0 text-xs text-muted-foreground">Not saved yet</span>}
        <ChevronRight aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
      </button>
    </li>
  )
}

/** A file that can't be used: why, and the way to get rid of it. */
function ProblemRow({
  prompt,
  unsaved,
  onDeleted
}: {
  prompt: PromptItem
  unsaved: boolean
  onDeleted: () => void
}): React.JSX.Element {
  const { name, problem, persona } = prompt
  const deletion = useDeletePrompt(name)
  const deleteButton = useRef<HTMLButtonElement>(null)
  const reason = problem?.line ? `Line ${problem.line}: ${problem.message}` : problem?.message

  return (
    <li className="flex flex-col">
      <div className="flex h-11 items-center gap-2.5">
        <span className="max-w-[45%] shrink-0 truncate font-mono text-[13px]" title={name}>
          {name}
        </span>
        <span className="min-w-0 flex-1 truncate text-xs text-destructive select-text" title={reason}>
          {reason}
        </span>
        {unsaved && <span className="shrink-0 text-xs text-muted-foreground">Not saved yet</span>}
        <Button
          ref={deleteButton}
          variant="ghost"
          size="sm"
          className="shrink-0 text-destructive"
          data-prompt={name}
          onClick={deletion.ask}
        >
          Delete…
        </Button>
      </div>
      <Fold open={deletion.asking}>
        {deletion.asking ? (
          <div className="pb-2.5">
            <DeletePrompt
              name={name}
              persona={persona}
              deleting={deletion.deleting}
              onDelete={() => void deletion.remove().then((gone) => gone && onDeleted())}
              onKeep={() => {
                deletion.keep()
                deleteButton.current?.focus()
              }}
            />
          </div>
        ) : null}
      </Fold>
      {deletion.problem && (
        <p role="alert" className="pb-2.5 text-xs text-destructive select-text">
          {deletion.problem}
        </p>
      )}
    </li>
  )
}
