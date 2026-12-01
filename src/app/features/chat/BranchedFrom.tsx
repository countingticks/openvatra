import type { BranchedFrom as Source } from '@app/core/generated'
import { useAppDispatch } from '@app/store/hooks'
import { navigated } from '@app/store/uiSlice'
import { Button } from '@app/ui/button'

/** The first line of a branched chat: where it was copied from. */
export function BranchedFrom({ source }: { source: Source }): React.JSX.Element {
  const dispatch = useAppDispatch()
  return (
    <div className="flex items-center gap-3 text-xs text-muted-foreground">
      <span className="h-px flex-1 bg-border" />
      <span>
        {source.title === null ? (
          'Branched from a deleted chat'
        ) : (
          <>
            Branched from{' '}
            <Button
              variant="link"
              className="inline h-auto p-0 text-xs"
              onClick={() => dispatch(navigated({ tab: 'chat', chatId: source.chatId }))}
            >
              {source.title}
            </Button>
          </>
        )}
      </span>
      <span className="h-px flex-1 bg-border" />
    </div>
  )
}
