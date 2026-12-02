import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { AttachmentChip } from '@app/ui/AttachmentChip'

describe('AttachmentChip', () => {
  it('shows only the name of a done file', () => {
    render(<AttachmentChip name="notes.md" status="done" />)
    expect(screen.getByText('notes.md')).toBeInTheDocument()
    expect(screen.queryByRole('status')).toBeNull()
  })

  it('says it is uploading', () => {
    render(<AttachmentChip name="notes.md" status="uploading" />)
    expect(screen.getByRole('status', { name: 'Uploading notes.md' })).toBeInTheDocument()
  })

  it('shows the error under the name', () => {
    render(<AttachmentChip name="pic.png" status="error" error="This file type can't be attached." />)
    expect(screen.getByText("This file type can't be attached.")).toBeInTheDocument()
  })

  it('removes through the × button', () => {
    const onRemove = vi.fn()
    render(<AttachmentChip name="notes.md" status="done" onRemove={onRemove} />)
    fireEvent.click(screen.getByRole('button', { name: 'Remove notes.md' }))
    expect(onRemove).toHaveBeenCalledOnce()
  })

  it('makes the name a preview button when it can be opened', () => {
    const onOpen = vi.fn()
    render(<AttachmentChip name="notes.md" status="done" onOpen={onOpen} />)
    fireEvent.click(screen.getByRole('button', { name: 'Preview notes.md' }))
    expect(onOpen).toHaveBeenCalledOnce()
  })

  it('shows the thumbnail in place of the file icon', () => {
    render(<AttachmentChip name="shot.png" status="done" thumbnail="data:image/png;base64,AAAA" />)
    expect(screen.getByRole('presentation')).toHaveAttribute('src', 'data:image/png;base64,AAAA')
  })

  it('still shows the spinner while a thumbnail is there and the file uploads', () => {
    render(<AttachmentChip name="shot.png" status="uploading" thumbnail="data:image/png;base64,AAAA" />)
    expect(screen.getByRole('status', { name: 'Uploading shot.png' })).toBeInTheDocument()
  })

  it('shows a warning with its action, which a click runs', () => {
    const onClick = vi.fn()
    render(
      <AttachmentChip
        name="shot.png"
        status="done"
        warning={{ text: "This model can't see images", action: { label: 'Switch to Seer', onClick } }}
      />
    )
    expect(screen.getByText("This model can't see images")).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Switch to Seer' }))
    expect(onClick).toHaveBeenCalledOnce()
  })

  it('shows only the error when there is also a warning', () => {
    render(<AttachmentChip name="shot.png" status="error" error="No." warning={{ text: 'A warning' }} />)
    expect(screen.getByText('No.')).toBeInTheDocument()
    expect(screen.queryByText('A warning')).toBeNull()
  })
})
