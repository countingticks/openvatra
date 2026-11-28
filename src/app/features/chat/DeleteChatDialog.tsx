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

const maxTitleChars = 60

interface DeleteChatDialogProps {
  title: string
  open: boolean
  onOpenChange(open: boolean): void
  onConfirm(): void
}

/** Asks before a chat goes for good; Cancel has focus, so Enter never deletes by accident. */
export function DeleteChatDialog({
  title,
  open,
  onOpenChange,
  onConfirm
}: DeleteChatDialogProps): React.JSX.Element {
  const cancel = useRef<HTMLButtonElement>(null)
  const letters = Array.from(title)
  const shortTitle = letters.length > maxTitleChars ? `${letters.slice(0, maxTitleChars).join('')}…` : title

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent showCloseButton={false} initialFocus={cancel} className="sm:max-w-[400px]">
        <DialogTitle>Delete chat</DialogTitle>
        <DialogDescription>
          Are you sure you want to delete “{shortTitle}”? This can&apos;t be undone.
        </DialogDescription>
        <DialogFooter className="mx-0 mb-0 border-t-0 bg-transparent p-0">
          <DialogClose ref={cancel} render={<Button variant="outline" />}>
            Cancel
          </DialogClose>
          <Button
            variant="destructive"
            className="bg-destructive text-white hover:bg-destructive/90 dark:bg-destructive/60"
            onClick={onConfirm}
          >
            Delete
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
