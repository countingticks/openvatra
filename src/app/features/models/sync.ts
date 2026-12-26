// Maps core's model and download events onto the RTK Query cache: retained values replace cached answers.
import type { DownloadsBody, StateBody } from '@app/core/generated'
import { coreApi } from '@app/core/coreApi'
import { coreEvent } from '@app/core/events'
import { keepNewest } from '@app/core/retained'
import type { AppStartListening } from '@app/store/store'

const cudaDone = (body: DownloadsBody | undefined): boolean =>
  body?.items.some((item) => item.id === 'engine-cuda' && item.state === 'done') ?? false

const ready = (body: StateBody | undefined): Set<string> =>
  new Set(body?.models.filter((model) => model.state === 'ready').map((model) => model.id))

export function registerModels(startListening: AppStartListening): void {
  const putModels = keepNewest<StateBody>(
    (dispatch) => dispatch(coreApi.util.getRunningQueryThunk('listModels', undefined)),
    (dispatch, data) => void dispatch(coreApi.util.upsertQueryData('listModels', undefined, data))
  )
  const putDownloads = keepNewest<DownloadsBody>(
    (dispatch) => dispatch(coreApi.util.getRunningQueryThunk('listDownloads', undefined)),
    (dispatch, data) => void dispatch(coreApi.util.upsertQueryData('listDownloads', undefined, data))
  )
  startListening({
    actionCreator: coreEvent,
    effect: (action, api) => {
      const event = action.payload
      switch (event.type) {
        case 'model.state': {
          // A load can end on the bundled build because the CUDA one didn't start, which /api/engines then reports.
          const before = ready(coreApi.endpoints.listModels.select()(api.getState()).data)
          const loaded = [...ready(event.data)].some((id) => !before.has(id))
          putModels(api.dispatch, event.data)
          if (loaded) api.dispatch(coreApi.util.invalidateTags(['engines']))
          return
        }
        case 'config.changed':
          // The chosen build decides which engine is in use and whether a fallback is worth telling.
          if (event.data.section === 'engine.llamaserver')
            api.dispatch(coreApi.util.invalidateTags(['engines']))
          // The free space and what is installed depend on the models folder.
          if (event.data.section === 'provider.llamacpp')
            api.dispatch(coreApi.util.invalidateTags(['catalog']))
          return
        case 'catalog.updated':
          // Core refreshed the suggestions on its own: what Get more models lists has changed.
          api.dispatch(coreApi.util.invalidateTags(['catalog']))
          return
        case 'download.progress': {
          // A CUDA build that just finished changes what /api/engines reports; ask once, on the change.
          const before = coreApi.endpoints.listDownloads.select()(api.getState()).data
          const finished = cudaDone(event.data) && !cudaDone(before)
          putDownloads(api.dispatch, event.data)
          if (finished) api.dispatch(coreApi.util.invalidateTags(['engines']))
          return
        }
      }
      // Other types are not this feature's.
    }
  })
}
