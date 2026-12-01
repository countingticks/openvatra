import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import type { ContextUse } from '@app/core/generated'
import { ContextPopover, type CompactState } from '@app/features/chat/ContextPopover'
import { renderWithStore } from '../../../renderWithStore'
import { showHint } from '../../../showHint'

const context: ContextUse = {
  used: 3140,
  size: 32768,
  parts: { system: 900, messages: 2240, messageCount: 6, search: 0, files: 0 }
}

describe('ContextPopover', () => {
  it.each([
    ['no context', null],
    ['a size of 0', { ...context, size: 0 }]
  ])('renders nothing for %s', (_case, value) => {
    const { container } = renderWithStore(<ContextPopover context={value} />)

    expect(container).toBeEmptyDOMElement()
  })

  it('hints its button as Context usage', async () => {
    renderWithStore(<ContextPopover context={context} />)

    expect(await showHint(screen.getByRole('button', { name: /^Context: / }))).toHaveTextContent(
      'Context usage'
    )
  })

  it('shows the use on its button, opens a dialog with the parts, and closes with Esc', async () => {
    renderWithStore(<ContextPopover context={context} />)
    const button = screen.getByRole('button', { name: 'Context: 3,140 of 32,768 tokens used. Show details' })
    expect(button).toHaveTextContent('3.1k / 32k')

    fireEvent.click(button)
    const dialog = await screen.findByRole('dialog', { name: 'Context usage' })

    expect(within(dialog).getByRole('heading', { level: 2, name: 'Context' })).toBeInTheDocument()
    for (const text of ['System prompt', '900', 'Messages (6)', '2,240', 'Free', '29,628'])
      expect(within(dialog).getByText(text)).toBeInTheDocument()

    fireEvent.keyDown(dialog, { key: 'Escape' })
    await waitFor(() =>
      expect(screen.queryByRole('dialog', { name: 'Context usage' })).not.toBeInTheDocument()
    )
  })

  describe('Compact now', () => {
    const open = async (state: CompactState): Promise<{ button: HTMLElement; onCompact: () => void }> => {
      const onCompact = vi.fn()
      renderWithStore(<ContextPopover context={context} compact={{ state, onCompact }} />)
      fireEvent.click(screen.getByRole('button', { name: /^Context: / }))
      const dialog = await screen.findByRole('dialog', { name: 'Context usage' })
      return {
        button: within(dialog).getByRole('button', { name: /^(Compact now|Summarising…)$/ }),
        onCompact
      }
    }

    it('calls onCompact once when ready and leaves the dialog open', async () => {
      const { button, onCompact } = await open('ready')

      fireEvent.click(button)

      expect(onCompact).toHaveBeenCalledTimes(1)
      expect(screen.getByRole('dialog', { name: 'Context usage' })).toBeInTheDocument()
    })

    it.each([
      ['answering', 'Stop the answer first'],
      ['interrupted', 'Continue the cut-off answer first'],
      ['empty', 'Nothing to summarise yet']
    ] as const)('%s: disabled, with the hint "%s"', async (state, text) => {
      const { button, onCompact } = await open(state)

      expect(button).toHaveAttribute('aria-disabled', 'true')
      expect(button).toHaveAttribute('aria-description', text)
      expect(await showHint(button)).toHaveTextContent(text)
      fireEvent.click(button)
      expect(onCompact).not.toHaveBeenCalled()
    })

    it('reads "Summarising…" while running, disabled and without a hint', async () => {
      const { button, onCompact } = await open('running')

      expect(button).toHaveAttribute('aria-disabled', 'true')
      expect(button).not.toHaveAttribute('aria-description')
      fireEvent.click(button)
      expect(onCompact).not.toHaveBeenCalled()
    })

    it('has no button without compact', async () => {
      renderWithStore(<ContextPopover context={context} />)
      fireEvent.click(screen.getByRole('button', { name: /^Context: / }))
      const dialog = await screen.findByRole('dialog', { name: 'Context usage' })

      expect(within(dialog).queryByRole('button')).toBeNull()
    })
  })
})
