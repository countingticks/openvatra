import { coreApi } from '@app/core/coreApi'
import { enqueueConfigWrite, type ConfigSectionWriter } from '@app/core/configWrite'
import type { GetConfigChatApiResponse, Settings as ChatSettings } from '@app/core/generated'
import type { AppDispatch, RootState } from '@app/store/store'

const chatSection: ConfigSectionWriter<ChatSettings, GetConfigChatApiResponse> = {
  name: 'chat',
  cached: (getState) => coreApi.endpoints.getConfigChat.select()(getState()).data,
  read: (dispatch) =>
    dispatch(coreApi.endpoints.getConfigChat.initiate(undefined, { subscribe: false })).unwrap(),
  remember: async (dispatch, entry) => {
    await dispatch(coreApi.util.upsertQueryData('getConfigChat', undefined, entry))
  },
  put: (dispatch, body) =>
    dispatch(coreApi.endpoints.putConfigChat.initiate({ body }, { track: false })).unwrap()
}

/** Saves the instructions every chat gets; `lastModel` and `lastOptions` stay as core has them. */
export function updateChatInstructions(
  text: string
): (dispatch: AppDispatch, getState: () => RootState) => Promise<void> {
  return (dispatch, getState) => enqueueConfigWrite(chatSection, { instructions: text }, dispatch, getState)
}
