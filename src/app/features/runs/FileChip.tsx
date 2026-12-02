import { useAttachmentImageQuery } from '@app/core/attachments'
import type { Attachment } from '@app/core/generated'
import { AttachmentChip, type ChipWarning } from '@app/ui/AttachmentChip'

interface FileChipProps {
  name: string
  status: 'uploading' | 'done' | 'error'
  /** Done chips: an image's thumbnail is fetched from core. */
  attachment?: Attachment
  /** An image that has no attachment yet (still uploading) shows the image icon. */
  image?: boolean
  error?: string
  warning?: ChipWarning
  onRemove?(): void
  onOpen?(): void
}

/** An AttachmentChip that shows an image attachment's thumbnail. */
export function FileChip({ attachment, image, ...chip }: FileChipProps): React.JSX.Element {
  const isImage = attachment?.kind === 'image'
  const thumbnail = useAttachmentImageQuery(
    { id: attachment?.id ?? '', thumb: true },
    { skip: !isImage }
  ).data
  return <AttachmentChip {...chip} image={isImage || image} thumbnail={isImage ? thumbnail : undefined} />
}
