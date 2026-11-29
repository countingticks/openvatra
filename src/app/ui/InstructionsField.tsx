import { useState } from 'react'

const maxLength = 4000
// The counter appears only when the limit is near, so a short text carries no clutter.
const counterFrom = 3500

/**
 * A text box for instructions. It keeps its own text while focused and hands it over on blur, only when it changed;
 * a new `value` replaces the text when the box is not being edited.
 */
export function InstructionsField({
  id,
  value,
  onCommit,
  describedBy
}: {
  id: string
  value: string
  onCommit(text: string): void
  describedBy?: string
}): React.JSX.Element {
  const [draft, setDraft] = useState<{ text: string; from: string } | null>(null)
  const [focused, setFocused] = useState(false)
  // Derived, not synced in an effect: the draft stands while the box is focused or until `value` moves on from
  // what it was when typing began (the save came back), so the text does not flicker back to the old value.
  const text = draft !== null && (focused || draft.from === value) ? draft.text : value
  const counterId = `${id}-count`

  return (
    <>
      <textarea
        id={id}
        value={text}
        rows={4}
        maxLength={maxLength}
        aria-describedby={
          [describedBy, text.length > counterFrom ? counterId : undefined].filter(Boolean).join(' ') ||
          undefined
        }
        onFocus={() => setFocused(true)}
        onChange={(event) => setDraft({ text: event.target.value, from: value })}
        onBlur={() => {
          setFocused(false)
          if (text !== value) onCommit(text)
        }}
        className="block w-full resize-y rounded-md border border-border bg-background px-2.5 py-2 text-[13px] leading-relaxed outline-none focus-visible:ring-2 focus-visible:ring-ring"
      />
      {text.length > counterFrom && (
        <p
          id={counterId}
          aria-live="polite"
          className="text-right text-xs text-muted-foreground tabular-nums"
        >
          {text.length.toLocaleString('en-US')} / {maxLength.toLocaleString('en-US')}
        </p>
      )}
    </>
  )
}
