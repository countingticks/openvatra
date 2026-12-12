import { act, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { liveDeltas, type DeltaEvent } from '@app/core/events'
import { useLiveAnswer } from '@app/features/runs'
import { endFakeFrames } from '../../../endFakeFrames'
import { renderWithStore } from '../../../renderWithStore'

const delta = (text: string, n: number): DeltaEvent =>
  ({ type: 'message.delta', stream: 'run:r1', v: 1, time: 0, data: { text, n } }) as DeltaEvent

let renders = 0

function Live(): React.JSX.Element {
  renders++
  const live = useLiveAnswer('r1')
  return <p>live: {live?.text ?? ''}</p>
}

describe('useLiveAnswer', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['requestAnimationFrame', 'cancelAnimationFrame'] })
    renders = 0
  })

  afterEach(() => {
    endFakeFrames()
  })

  it('renders once per frame with every delta of that frame', () => {
    const { store } = renderWithStore(<Live />)
    const before = renders

    act(() => {
      store.dispatch(liveDeltas([delta('a', 1)]))
      store.dispatch(liveDeltas([delta('b', 2)]))
      store.dispatch(liveDeltas([delta('c', 3)]))
    })
    expect(renders).toBe(before)
    act(() => vi.advanceTimersToNextFrame())

    expect(renders).toBe(before + 1)
    expect(screen.getByText('live: abc')).toBeInTheDocument()

    act(() => store.dispatch(liveDeltas([delta('d', 4)])))
    act(() => vi.advanceTimersToNextFrame())
    expect(screen.getByText('live: abcd')).toBeInTheDocument()
  })
})
