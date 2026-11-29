import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { Hint, shortcutLabel } from '@app/ui/Hint'
import { hintShown, hoverTrigger, showHint } from '../../showHint'

describe('shortcutLabel', () => {
  it.each([
    ['Control+B', 'Ctrl+B'],
    ['Alt+ArrowLeft', 'Alt+←'],
    ['Alt+ArrowRight', 'Alt+→'],
    ['Escape', 'Esc'],
    ['Control+Comma', 'Ctrl+,'],
    ['Control+1', 'Ctrl+1'],
    ['Enter', 'Enter']
  ])('maps %s to %s', (keys, expected) => {
    expect(shortcutLabel(keys)).toBe(expected)
  })
})

describe('Hint', () => {
  afterEach(() => {
    vi.useRealTimers()
  })

  it('shows its label when the trigger is hovered', async () => {
    render(
      <Hint label="Copy">
        <button type="button">Go</button>
      </Hint>
    )

    expect(await showHint(screen.getByRole('button'))).toHaveTextContent('Copy')
  })

  it('shows the shortcut after the label', async () => {
    render(
      <Hint label="Copy" shortcut="Control+B">
        <button type="button">Go</button>
      </Hint>
    )

    expect(await showHint(screen.getByRole('button'))).toHaveTextContent('CopyCtrl+B')
  })

  it('opens on keyboard focus', async () => {
    render(
      <Hint label="Copy">
        <button type="button">Go</button>
      </Hint>
    )

    fireEvent.focus(screen.getByRole('button'))

    await waitFor(() => expect(hintShown()).not.toBeNull(), { timeout: 2000 })
  })

  it('closes on Escape', async () => {
    render(
      <Hint label="Copy">
        <button type="button">Go</button>
      </Hint>
    )
    await showHint(screen.getByRole('button'))

    fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })

    await waitFor(() => expect(hintShown()).toBeNull())
  })

  it('keeps the trigger own aria-label and click handler', () => {
    const onClick = vi.fn()
    render(
      <Hint label="Copy">
        <button type="button" aria-label="Copy answer" onClick={onClick} />
      </Hint>
    )

    fireEvent.click(screen.getByRole('button', { name: 'Copy answer' }))

    expect(onClick).toHaveBeenCalledOnce()
  })

  it('shows nothing for a null label and keeps the trigger element when a label arrives', async () => {
    vi.useFakeTimers()
    const { rerender } = render(
      <Hint label={null}>
        <button type="button">Go</button>
      </Hint>
    )
    const trigger = screen.getByRole('button')

    hoverTrigger(trigger)
    await act(() => vi.advanceTimersByTimeAsync(800))
    expect(hintShown()).toBeNull()

    rerender(
      <Hint label="Why">
        <button type="button">Go</button>
      </Hint>
    )

    expect(screen.getByRole('button')).toBe(trigger)
  })

  it('sets aria-description to the label only with describe', () => {
    const { rerender } = render(
      <Hint label="Because" describe>
        <button type="button">Go</button>
      </Hint>
    )
    expect(screen.getByRole('button')).toHaveAttribute('aria-description', 'Because')

    rerender(
      <Hint label="Because">
        <button type="button">Go</button>
      </Hint>
    )
    expect(screen.getByRole('button')).not.toHaveAttribute('aria-description')
  })

  it('closes on click by default', async () => {
    render(
      <Hint label="Copy">
        <button type="button">Go</button>
      </Hint>
    )
    await showHint(screen.getByRole('button'))

    fireEvent.click(screen.getByRole('button'))

    await waitFor(() => expect(hintShown()).toBeNull())
  })

  it('stays open on click with stayOnClick and shows the rerendered label', async () => {
    const { rerender } = render(
      <Hint label="Copy" stayOnClick>
        <button type="button">Go</button>
      </Hint>
    )
    await showHint(screen.getByRole('button'))

    fireEvent.click(screen.getByRole('button'))
    rerender(
      <Hint label="Copied" stayOnClick>
        <button type="button">Go</button>
      </Hint>
    )

    await waitFor(() => expect(hintShown()).toHaveTextContent('Copied'))
  })
})
