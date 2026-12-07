import { coreApi } from '@app/core/coreApi'
import { enqueueConfigWrite, type ConfigSectionWriter } from '@app/core/configWrite'
import type { GetConfigSearchApiResponse, SearchSettings } from '@app/core/generated'
import type { AppDispatch, RootState } from '@app/store/store'

const searchSection: ConfigSectionWriter<SearchSettings, GetConfigSearchApiResponse> = {
  name: 'search',
  cached: (getState) => coreApi.endpoints.getConfigSearch.select()(getState()).data,
  read: (dispatch) =>
    dispatch(coreApi.endpoints.getConfigSearch.initiate(undefined, { subscribe: false })).unwrap(),
  remember: async (dispatch, entry) => {
    await dispatch(coreApi.util.upsertQueryData('getConfigSearch', undefined, entry))
  },
  put: (dispatch, body) =>
    dispatch(coreApi.endpoints.putConfigSearch.initiate({ body }, { track: false })).unwrap()
}

/** Saves the web search provider and SearXNG address; what the change leaves out stays as core has it. */
export function updateSearchSettings(
  change: Partial<SearchSettings>
): (dispatch: AppDispatch, getState: () => RootState) => Promise<void> {
  return (dispatch, getState) => enqueueConfigWrite(searchSection, change, dispatch, getState)
}
