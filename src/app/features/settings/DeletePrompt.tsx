import { useLayoutEffect, useRef } from 'react'
import { Button } from '@app/ui/button'

/** The question before a prompt's file goes to the Recycle Bin. */
export function DeletePrompt({
  name,
  persona,
  deleting,
  onDelete,
  onKeep
}: {
  name: string
  persona: boolean
  deleting: boolean
  onDelete(): void
  onKeep(): void
}): React.JSX.Element {
  const box = useRef<HTMLDivElement>(null)
  const keep = useRef<HTMLButtonElement>(null)
  useLayoutEffect(() => {
    keep.current?.focus({ preventScroll: true })
    // It is taller than the buttons it takes the place of; jsdom has no scrollIntoView.
    box.current?.scrollIntoView?.({ block: 'nearest' })
  }, [])

  return (
    <div
      ref={box}
      role="alert"
      className="flex scroll-mb-6 items-center gap-2 rounded-[10px] border border-border p-3 text-[13px] select-none"
    >
      <p className="min-w-0 flex-1 wrap-anywhere">
        Move “{name}” to the Recycle Bin?{persona && ' Chats that use it go on without it.'}
      </p>
      <Button ref={keep} variant="outline" size="sm" disabled={deleting} onClick={onKeep}>
        Keep
      </Button>
      <Button variant="destructive" size="sm" disabled={deleting} onClick={onDelete}>
        Move to Recycle Bin
      </Button>
    </div>
  )
}
