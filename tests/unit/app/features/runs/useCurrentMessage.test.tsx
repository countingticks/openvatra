import { act, fireEvent, render, screen } from '@testing-library/react'
import { useRef } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useCurrentMessage } from '@app/features/runs/useCurrentMessage'

const keys = ['a', 'b', 'c']

function Probe(): React.JSX.Element {
  const scroller = useRef<HTMLDivElement>(null)
  const current = useCurrentMessage(scroller, keys)
  return (
    <>
      <div ref={scroller} role="log">
        {keys.map((key) => (
          <div key={key} data-message={key} />
        ))}
      </div>
      <p role="status">{current ?? 'none'}</p>
    </>
  )
}

// The log's view starts at 100 and is 500 px tall: the band ends at 100 + 200 = 300.
let tops: Record<string, number> = {}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['requestAnimationFrame', 'cancelAnimationFrame'] })
  tops = { a: 400, b: 700, c: 1000 }
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
    return {
      top: this.getAttribute('role') === 'log' ? 100 : (tops[this.dataset.message ?? ''] ?? 0)
    } as DOMRect
  })
  vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockReturnValue(500)
})

afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
})

const scrollTo = (next: Record<string, number>): void => {
  tops = next
  fireEvent.scroll(screen.getByRole('log'))
  act(() => vi.advanceTimersToNextFrame())
}

describe('useCurrentMessage', () => {
  it('reads null when no message has reached the top 40%', () => {
    render(<Probe />)
    act(() => vi.advanceTimersToNextFrame())

    expect(screen.getByRole('status')).toHaveTextContent('none')
  })

  it('takes the message in the band, and the last of two passed messages', () => {
    render(<Probe />)

    scrollTo({ a: 150, b: 450, c: 800 })
    expect(screen.getByRole('status')).toHaveTextContent('a')

    scrollTo({ a: -300, b: 250, c: 600 })
    expect(screen.getByRole('status')).toHaveTextContent('b')
  })

  it('counts a message that left upwards, but not one scrolled back below the band', () => {
    render(<Probe />)
    scrollTo({ a: -900, b: -600, c: 100 })
    expect(screen.getByRole('status')).toHaveTextContent('c')

    // Scrolling back in one step: b and c jump from above the band to below it.
    scrollTo({ a: 150, b: 700, c: 1000 })
    expect(screen.getByRole('status')).toHaveTextContent('a')
  })

  it('measures once per frame, however many scroll events came', () => {
    render(<Probe />)
    tops = { a: 100, b: 700, c: 1000 }
    fireEvent.scroll(screen.getByRole('log'))
    fireEvent.scroll(screen.getByRole('log'))
    expect(screen.getByRole('status')).toHaveTextContent('none')

    act(() => vi.advanceTimersToNextFrame())
    expect(screen.getByRole('status')).toHaveTextContent('a')
  })
})
