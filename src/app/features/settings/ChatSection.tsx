import { useId, useState } from 'react'
import { useGetConfigChatQuery } from '@app/core/generated'
import { useAppDispatch } from '@app/store/hooks'
import { InstructionsField } from '@app/ui/InstructionsField'
import { Label } from '@app/ui/label'
import { updateChatInstructions } from './chatSettings'
import { WebSearchSettings } from './WebSearchSettings'

/** The Chat settings: instructions added to every chat, saved when the box is left. */
export function ChatSection(): React.JSX.Element {
  const dispatch = useAppDispatch()
  const { data } = useGetConfigChatQuery()
  const [failed, setFailed] = useState(false)
  const ids = { field: useId(), hint: useId() }

  function commit(text: string): void {
    dispatch(updateChatInstructions(text)).then(
      () => setFailed(false),
      () => setFailed(true)
    )
  }

  return (
    <>
      <div className="flex flex-col gap-2 border-b border-border py-4">
        <div className="flex flex-col gap-0.5">
          <Label htmlFor={ids.field} className="text-sm">
            Instructions
          </Label>
          <p id={ids.hint} className="text-[12.5px] text-muted-foreground">
            Added to every chat
          </p>
        </div>
        <InstructionsField
          id={ids.field}
          value={data?.value.instructions ?? ''}
          onCommit={commit}
          describedBy={ids.hint}
        />
        {failed && (
          <p role="alert" className="text-xs text-destructive">
            {"Couldn't save. Try again."}
          </p>
        )}
      </div>
      <WebSearchSettings />
    </>
  )
}
