import { act, render, screen } from '@testing-library/react'
import { useRef } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useCurrentMessage } from '@app/features/runs/useCurrentMessage'

const keys = ['a', 'b', 'c']

function Probe(): React.JSX.Element {
  const scroller = useRef<HTMLDivElement>(null)
  const current = useCurrentMessage(scroller, keys)
  return (
    <>
      <div ref={scroller}>
        {keys.map((key) => (
          <div key={key} data-message={key} />
        ))}
      </div>
      <p role="status">{current ?? 'none'}</p>
    </>
  )
}

interface Fake {
  options: IntersectionObserverInit
  observed: Element[]
  callback: IntersectionObserverCallback
}

describe('useCurrentMessage', () => {
  let observers: Fake[] = []
  beforeEach(() => {
    observers = []
    vi.stubGlobal(
      'IntersectionObserver',
      class {
        private readonly fake: Fake
        constructor(callback: IntersectionObserverCallback, options: IntersectionObserverInit) {
          this.fake = { options, observed: [], callback }
          observers.push(this.fake)
        }
        observe(element: Element): void {
          this.fake.observed.push(element)
        }
        disconnect = vi.fn()
        unobserve = vi.fn()
      }
    )
  })
  afterEach(() => vi.unstubAllGlobals())

  const report = (...seen: Array<[key: string, isIntersecting: boolean, top: number]>): void => {
    const fake = observers.at(-1)!
    const entries = seen.map(([key, isIntersecting, top]) => ({
      target: fake.observed.find((el) => (el as HTMLElement).dataset.message === key),
      isIntersecting,
      boundingClientRect: { top },
      rootBounds: { top: 0 }
    }))
    act(() => fake.callback(entries as unknown as IntersectionObserverEntry[], {} as IntersectionObserver))
  }

  it('observes the three messages with the top 40% as its root margin', () => {
    render(<Probe />)

    expect(observers).toHaveLength(1)
    expect(observers[0].observed.map((el) => (el as HTMLElement).dataset.message)).toEqual(keys)
    expect(observers[0].options).toMatchObject({ rootMargin: '0px 0px -60% 0px', threshold: 0 })
  })

  it('takes the message in the band, and the last of two passed messages', () => {
    render(<Probe />)

    report(['a', true, 10], ['b', false, 500], ['c', false, 900])
    expect(screen.getByRole('status')).toHaveTextContent('a')

    report(['a', false, -300], ['b', true, 20])
    expect(screen.getByRole('status')).toHaveTextContent('b')
  })

  it('keeps a message that left upwards and drops one that left downwards', () => {
    render(<Probe />)
    report(['a', true, 10], ['b', true, 20])
    expect(screen.getByRole('status')).toHaveTextContent('b')

    report(['b', false, 600])
    expect(screen.getByRole('status')).toHaveTextContent('a')

    report(['a', false, -400])
    expect(screen.getByRole('status')).toHaveTextContent('a')
  })

  it('reads null when nothing has passed, or without IntersectionObserver', () => {
    render(<Probe />)
    report(['a', false, 300], ['b', false, 600])
    expect(screen.getByRole('status')).toHaveTextContent('none')

    vi.stubGlobal('IntersectionObserver', undefined)
    render(<Probe />)
    expect(screen.getAllByRole('status')[1]).toHaveTextContent('none')
  })
})
