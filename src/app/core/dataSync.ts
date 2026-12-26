// Keeps GET /api/data's cached answer current: data.changed is retained and says the whole of it.
import type { AppStartListening } from '@app/store/store'
import { coreApi } from './coreApi'
import { coreEvent } from './events'
import type { DataBody } from './generated'
import { keepNewest } from './retained'

export function registerDataSync(startListening: AppStartListening): void {
  const put = keepNewest<DataBody>(
    (dispatch) => dispatch(coreApi.util.getRunningQueryThunk('getData', undefined)),
    (dispatch, data) => void dispatch(coreApi.util.upsertQueryData('getData', undefined, data))
  )
  startListening({
    actionCreator: coreEvent,
    effect: ({ payload: event }, api) => {
      if (event.type === 'data.changed') put(api.dispatch, event.data)
    }
  })
}
