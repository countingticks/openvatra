import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { AttachmentChip } from '@app/ui/AttachmentChip'

describe('AttachmentChip', () => {
  it('shows the name, size and tokens of a done file', () => {
    render(<AttachmentChip name="notes.md" size={2048} tokens={512} status="done" />)
    expect(screen.getByText('notes.md')).toBeInTheDocument()
    expect(screen.getByText('2 KB · 512 tokens')).toBeInTheDocument()
  })

  it('says it is uploading', () => {
    render(<AttachmentChip name="notes.md" size={2048} status="uploading" />)
    expect(screen.getByRole('status', { name: 'Uploading notes.md' })).toBeInTheDocument()
  })

  it('shows the error instead of the size', () => {
    render(
      <AttachmentChip name="pic.png" size={2048} status="error" error="This file type can't be attached." />
    )
    expect(screen.getByText("This file type can't be attached.")).toBeInTheDocument()
    expect(screen.queryByText(/KB/)).not.toBeInTheDocument()
  })

  it('removes through the × button', () => {
    const onRemove = vi.fn()
    render(<AttachmentChip name="notes.md" size={10} status="done" onRemove={onRemove} />)
    fireEvent.click(screen.getByRole('button', { name: 'Remove notes.md' }))
    expect(onRemove).toHaveBeenCalledOnce()
  })

  it('makes the name a preview button when it can be opened', () => {
    const onOpen = vi.fn()
    render(<AttachmentChip name="notes.md" size={10} status="done" onOpen={onOpen} />)
    fireEvent.click(screen.getByRole('button', { name: 'Preview notes.md' }))
    expect(onOpen).toHaveBeenCalledOnce()
  })
})
