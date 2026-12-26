import { useRef } from 'react'
import { Button } from '@app/ui/button'
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogTitle
} from '@app/ui/dialog'

interface RestoreDialogProps {
  open: boolean
  title: string
  paragraphs: string[]
  /** The button that goes ahead. */
  action: string
  /** What it says while core restarts. */
  doing: string
  /** Core is restarting: nothing can be taken back. */
  busy: boolean
  onConfirm(): void
  onCancel(): void
  finalFocus(): HTMLElement | null
}

/** Asks before the data is replaced, by a restore or its undo; Cancel has the focus. */
export function RestoreDialog({
  open,
  title,
  paragraphs,
  action,
  doing,
  busy,
  onConfirm,
  onCancel,
  finalFocus
}: RestoreDialogProps): React.JSX.Element {
  const cancel = useRef<HTMLButtonElement>(null)

  return (
    <Dialog open={open} onOpenChange={(next) => !next && !busy && onCancel()}>
      <DialogContent
        showCloseButton={false}
        initialFocus={cancel}
        finalFocus={finalFocus}
        className="sm:max-w-[400px]"
      >
        <DialogTitle>{title}</DialogTitle>
        <DialogDescription render={<div />} className="flex flex-col gap-2">
          {paragraphs.map((text) => (
            <p key={text}>{text}</p>
          ))}
        </DialogDescription>
        <DialogFooter className="mx-0 mb-0 border-t-0 bg-transparent p-0">
          <DialogClose ref={cancel} disabled={busy} render={<Button variant="outline" />}>
            Cancel
          </DialogClose>
          <Button disabled={busy} onClick={onConfirm}>
            {busy ? doing : action}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
