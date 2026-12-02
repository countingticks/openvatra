import type { Attachment } from '@app/core/generated'
import { useAttachmentTextQuery } from '@app/core/attachments'
import { formatFileSize } from '@app/lib/formatFileSize'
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
      <DialogContent className="gap-3 sm:max-w-[640px]">
        {attachment && (
          <>
            {/* Name and size on one line; a long name is cut, the whole name is its tooltip. */}
            <div className="flex min-w-0 items-baseline gap-2 pr-8">
              <DialogTitle title={attachment.name} className="min-w-0 truncate leading-normal">
                {attachment.name}
              </DialogTitle>
              <DialogDescription className="shrink-0">{formatFileSize(attachment.size)}</DialogDescription>
            </div>
            <Body id={attachment.id} />
          </>
        )}
      </DialogContent>
    </Dialog>
  )
}
