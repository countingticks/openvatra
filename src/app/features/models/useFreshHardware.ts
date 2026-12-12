import { useEffect, useRef, useState } from 'react'
import { selectConnection } from '@app/core/connectionSlice'
import { useGetHardwareQuery, useRefreshHardwareMutation } from '@app/core/generated'
import { useAppSelector } from '@app/store/hooks'
import { useModels } from './useModels'

const settleMs = 1000
const pollMs = 3000

/**
 * Keeps the card's memory bar current while the card is on screen and the window has focus: reads the hardware every
 * 3 s, and at once on focus, since other programs change the free memory at any time. Asks core to measure on mount,
 * and again 1 s after a model turned ready or stopped; a second model that settles while that refresh is pending
 * shares it. `fresh` turns true once the mount's refresh has answered (success or error), and stays true.
 */
export function useFreshHardware(): { fresh: boolean } {
  const [refresh] = useRefreshHardwareMutation()
  const [fresh, setFresh] = useState(false)
  const connected = useAppSelector(selectConnection) !== null
  const [focused, setFocused] = useState(() => document.hasFocus())
  const { refetch } = useGetHardwareQuery(undefined, { pollingInterval: connected && focused ? pollMs : 0 })
  const models = useModels()
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const states = useRef<Map<string, string> | null>(null)

  // Without a connection there is nobody to ask; the first one that arrives counts as the mount.
  useEffect(() => {
    if (!connected) return
    void refresh().then(() => setFresh(true))
  }, [connected, refresh])

  useEffect(() => {
    const onFocus = (): void => {
      setFocused(true)
      if (connected) void refetch()
    }
    const onBlur = (): void => setFocused(false)
    window.addEventListener('focus', onFocus)
    window.addEventListener('blur', onBlur)
    return () => {
      window.removeEventListener('focus', onFocus)
      window.removeEventListener('blur', onBlur)
    }
  }, [connected, refetch])

  useEffect(() => () => clearTimeout(timer.current), [])

  useEffect(() => {
    const before = states.current
    states.current = new Map(models.map((model) => [model.id, model.state]))
    if (!before || timer.current !== undefined) return
    const settled = models.some((model) => {
      const was = before.get(model.id)
      return (
        was !== undefined && was !== model.state && (model.state === 'ready' || model.state === 'stopped')
      )
    })
    if (!settled) return
    timer.current = setTimeout(() => {
      timer.current = undefined
      void refresh()
    }, settleMs)
  }, [models, refresh])

  return { fresh }
}
