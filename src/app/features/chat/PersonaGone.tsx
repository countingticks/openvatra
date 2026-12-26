import { useState } from 'react'
import { useListPromptsQuery, type ChatOptions } from '@app/core/generated'
import { Hint } from '@app/ui/Hint'
import { useChatOptions } from './useChatOptions'

/** "Persona not found: tutor" with Remove; draws nothing while the chat's persona is there or the list isn't known. */
export function PersonaGone({
  chatId,
  model,
  onRemoved
}: {
  chatId: string | undefined
  model: string | null
  onRemoved(): void
}): React.JSX.Element | null {
  const { options, set } = useChatOptions(chatId, model)
  // Core ignores a persona it has no sound file for. A failed second read keeps the list of the first.
  const { data } = useListPromptsQuery()
  const [failed, setFailed] = useState(false)
  const name = options.persona
  const there = data?.prompts.some((prompt) => prompt.name === name && prompt.persona && !prompt.problem)
  if (!name || !data || there) return null
  const text = `Persona not found: ${name}`

  function remove(): void {
    setFailed(false)
    const next: ChatOptions = { ...options }
    delete next.persona
    set(next).then(onRemoved, () => setFailed(true))
  }

  return (
    <div className="flex min-w-0 items-center gap-0.5 pl-2 text-xs">
      {failed ? (
        <p role="alert" className="truncate text-destructive">
          {"Couldn't save. Try again."}
        </p>
      ) : (
        <Hint label={text}>
          <p role="status" className="min-w-0 truncate text-muted-foreground">
            {text}
          </p>
        </Hint>
      )}
      <button
        type="button"
        aria-label="Remove the persona from this chat"
        onClick={remove}
        className="shrink-0 rounded-sm px-1.5 py-0.5 font-medium hover:bg-accent focus-visible:bg-focus-fill focus-visible:outline-hidden"
      >
        Remove
      </button>
    </div>
  )
}
