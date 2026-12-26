import type { AppDispatch } from '@app/store/store'
import { coreApi } from './coreApi'

/** Prompts are files that other programs change: the list is read again whenever the window gets the focus. */
export function followPrompts(dispatch: AppDispatch): void {
  // For the window's life. With nothing showing the list, the kept answer goes and core isn't asked.
  window.addEventListener('focus', () => dispatch(coreApi.util.invalidateTags(['prompts'])))
}
