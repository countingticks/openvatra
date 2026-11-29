import { act, fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { Expandable } from '@app/ui/Expandable'
import { measureLines } from '@app/ui/expandableMeasure'

vi.mock('@app/ui/expandableMeasure', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@app/ui/expandableMeasure')>()),
  measureLines: vi.fn()
}))

let resized: () => void = () => {}

beforeEach(() => {
  vi.mocked(measureLines).mockReset()
  vi.stubGlobal(
    'ResizeObserver',
    class {
      constructor(callback: () => void) {
        resized = () => act(() => callback())
      }
      observe = vi.fn()
      disconnect = vi.fn()
    }
  )
})

const box = (): React.JSX.Element => (
  <Expandable collapseOver={15} showLines={12} fade="white">
    <p>body</p>
  </Expandable>
)

const region = (): HTMLElement => screen.getByText('body').parentElement!.parentElement!

describe('Expandable', () => {
  it('collapses content over the limit behind Expand', () => {
    vi.mocked(measureLines).mockReturnValue(20)
    render(box())

    const expand = screen.getByRole('button', { name: 'Expand' })
    expect(expand).toHaveAttribute('aria-expanded', 'false')
    expect(region()).toHaveAttribute('id', expand.getAttribute('aria-controls'))
    expect(region()).toHaveAttribute('data-state', 'collapsed')
  })

  it('opens with Expand and closes again with Collapse', () => {
    vi.mocked(measureLines).mockReturnValue(20)
    render(box())

    fireEvent.click(screen.getByRole('button', { name: 'Expand' }))
    expect(screen.getByRole('button', { name: 'Collapse' })).toHaveAttribute('aria-expanded', 'true')
    expect(region()).toHaveAttribute('data-state', 'open')

    fireEvent.click(screen.getByRole('button', { name: 'Collapse' }))
    expect(screen.getByRole('button', { name: 'Expand' })).toBeInTheDocument()
    expect(region()).toHaveAttribute('data-state', 'collapsed')
  })

  it('leaves content at the limit alone', () => {
    vi.mocked(measureLines).mockReturnValue(15)
    render(box())

    expect(screen.queryByRole('button')).toBeNull()
    expect(region()).not.toHaveAttribute('data-state')
  })

  it('brings the button when the content grows past the limit', () => {
    vi.mocked(measureLines).mockReturnValue(10)
    render(box())
    expect(screen.queryByRole('button')).toBeNull()

    vi.mocked(measureLines).mockReturnValue(20)
    resized()

    expect(screen.getByRole('button', { name: 'Expand' })).toBeInTheDocument()
  })

  it('starts collapsed again after a remount', () => {
    vi.mocked(measureLines).mockReturnValue(20)
    const { unmount } = render(box())
    fireEvent.click(screen.getByRole('button', { name: 'Expand' }))
    unmount()

    render(box())

    expect(screen.getByRole('button', { name: 'Expand' })).toBeInTheDocument()
  })
})
