// App-wide shortcuts: Ctrl+K (command palette), Ctrl+N (new chat), Ctrl+Shift+N (new temporary chat), Ctrl+, (Settings),
// Ctrl+W (close window), Ctrl+Q (quit), Alt+← / Alt+→ (back / forward).
import { useEffect } from 'react'
import { usePlatform } from '@app/platform/usePlatform'
import { useAppDispatch, useAppSelector } from '@app/store/hooks'
import {
  navigated,
  paletteToggled,
  selectPaletteOpen,
  settingsOpened,
  wentBack,
  wentForward
} from '@app/store/uiSlice'

export function useAppShortcuts(): void {
  const dispatch = useAppDispatch()
  const platform = usePlatform()
  const paletteOpen = useAppSelector(selectPaletteOpen)

  useEffect(() => {
    function onKeyDown(event: KeyboardEvent): void {
      if (event.metaKey) return

      if (event.shiftKey) {
        if (!event.ctrlKey || event.altKey || event.key.toLowerCase() !== 'n') return
        dispatch(navigated({ tab: 'chat', temporary: true }))
        event.preventDefault()
        return
      }

      if (event.altKey && !event.ctrlKey) {
        if (event.key === 'ArrowLeft') dispatch(wentBack())
        else if (event.key === 'ArrowRight') dispatch(wentForward())
        else return
        event.preventDefault()
        return
      }

      if (!event.ctrlKey || event.altKey) return
      const key = event.key.toLowerCase()
      if (key === 'k') {
        // Settings and popovers are dialogs too: Ctrl+K inside one does nothing, but it still closes the palette.
        const inDialog = event.target instanceof Element && event.target.closest('[role="dialog"]')
        if (inDialog && !paletteOpen) {
          event.preventDefault()
          return
        }
        dispatch(paletteToggled())
      } else if (key === ',') dispatch(settingsOpened())
      else if (key === 'n') dispatch(navigated({ tab: 'chat' }))
      else if (key === 'w' && platform.window)
        void platform.window.close().catch((error) => console.error(error))
      else if (key === 'q' && platform.quit) void platform.quit().catch((error) => console.error(error))
      else return
      event.preventDefault()
    }

    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [dispatch, platform, paletteOpen])
}
