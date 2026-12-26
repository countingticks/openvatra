import { useEffect, useRef } from 'react'
import { useUpdateChatMutation } from '@app/core/generated'
import { Button } from '@app/ui/button'
import { Hint } from '@app/ui/Hint'

/** What stands beside "Temporary chat" in the title row: that the chat isn't saved, and Save. */
export function TemporaryNotice({ chatId, onSaved }: { chatId: string; onSaved(): void }): React.JSX.Element {
  const [updateChat, { isLoading, isError }] = useUpdateChatMutation()
  const button = useRef<HTMLButtonElement>(null)

  // Save loses the focus as it is disabled. Unless something else took it meanwhile, it goes on from there.
  const hasFocus = (): boolean =>
    document.activeElement === document.body || document.activeElement === button.current

  useEffect(() => {
    if (isError && document.activeElement === document.body) button.current?.focus()
  }, [isError])

  function save(): void {
    updateChat({ id: chatId, body: { temporary: false } })
      .unwrap()
      .then(
        () => {
          if (hasFocus()) onSaved()
        },
        (error: unknown) => console.error('Could not save a temporary chat', error)
      )
  }

  const text = isError ? "Couldn't save. Try again." : 'Not saved. Deleted when you leave it.'
  // The row is part of the title bar's drag region, where Windows would take the mouse from the hint and the button.
  return (
    <>
      <Hint label={text} side="bottom">
        {isError ? (
          <p
            key="error"
            role="alert"
            className="ml-2 min-w-0 truncate text-xs text-destructive [-webkit-app-region:no-drag]"
          >
            {text}
          </p>
        ) : (
          <p
            key="notice"
            className="ml-2 min-w-0 truncate text-xs text-muted-foreground [-webkit-app-region:no-drag]"
          >
            {text}
          </p>
        )}
      </Hint>
      <Button
        ref={button}
        variant="ghost"
        size="xs"
        aria-label="Save this chat"
        disabled={isLoading}
        className="ml-1 shrink-0 [-webkit-app-region:no-drag]"
        onClick={save}
      >
        Save
      </Button>
    </>
  )
}
