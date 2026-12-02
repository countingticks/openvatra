import type { Attachment } from '@app/core/generated'
import { useAttachmentTextQuery } from '@app/core/attachments'
import { formatFileSize } from '@app/lib/formatFileSize'
import { formatTokens } from '@app/lib/formatTokens'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@app/ui/dialog'

function Body({ id }: { id: string }): React.JSX.Element {
  const { data, isError, isLoading } = useAttachmentTextQuery({ id })
  if (isLoading) return <p className="text-muted-foreground">Loading…</p>
  if (isError || data === undefined) return <p className="text-destructive">Couldn&apos;t load this file.</p>
  return (
    <pre className="max-h-[60vh] overflow-auto rounded-lg bg-muted p-3 font-mono text-sm whitespace-pre-wrap">
      {data}
    </pre>
  )
}

/** The text the model read from an attached file, read-only; open while `attachment` is set. */
export function AttachmentPreview({
  attachment,
  onClose
}: {
  attachment: Attachment | null
  onClose(): void
}): React.JSX.Element {
  return (
    <Dialog open={attachment !== null} onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="sm:max-w-[640px]">
        {attachment && (
          <>
            <DialogTitle className="truncate pr-8">{attachment.name}</DialogTitle>
            <DialogDescription>
              {formatFileSize(attachment.size)} · {formatTokens(attachment.tokens)} tokens
            </DialogDescription>
            <Body id={attachment.id} />
          </>
        )}
      </DialogContent>
    </Dialog>
  )
}
