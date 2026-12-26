import type { AppDispatch } from '@app/store/store'

/**
 * Caches a retained event's value in place of the last answer. A request already on its way was answered from before
 * the event and RTK Query lets it win over an upsert, so the value is put back once it lands, unless a newer event came.
 */
export function keepNewest<Body>(
  running: (dispatch: AppDispatch) => Promise<unknown> | undefined,
  put: (dispatch: AppDispatch, data: Body) => void
): (dispatch: AppDispatch, data: Body) => void {
  let newest: Body | undefined
  return (dispatch, data) => {
    newest = data
    const asked = running(dispatch)
    put(dispatch, data)
    void asked?.then(() => {
      if (newest === data) put(dispatch, data)
    })
  }
}
