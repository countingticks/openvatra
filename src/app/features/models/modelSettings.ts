// The window's writes to core's two model sections, engine.llamaserver and provider.llamacpp. One at a time per
// store and section, each PUT with the rev it last saw, and the screen changes only when core answers (no optimistic
// update): a failure leaves the cached value as it was.
import { failureReason } from './modelText'
import type { AppDispatch, RootState } from '@app/store/store'
import { coreApi } from '@app/core/coreApi'
import { enqueueConfigWrite, type ConfigEntry, type ConfigSectionWriter } from '@app/core/configWrite'
import type {
  GetConfigEngineLlamaserverApiResponse,
  GetConfigProviderLlamacppApiResponse,
  LlamaCppSettings,
  LlamaServerSettings
} from '@app/core/generated'

/** core's defaults for engine.llamaserver (llamaserver.DefaultSettings). */
export const defaultEngineSettings: Readonly<LlamaServerSettings> = { build: 'auto', path: null }

/** core's defaults for provider.llamacpp (llamacpp.DefaultSettings). */
export const defaultLlamacppSettings: Readonly<LlamaCppSettings> = {
  embeddingModel: null,
  idleUnloadMinutes: 15,
  modelsDir: null,
  options: {}
}

const engineSection: ConfigSectionWriter<LlamaServerSettings, GetConfigEngineLlamaserverApiResponse> = {
  name: 'engine.llamaserver',
  cached: (getState) => coreApi.endpoints.getConfigEngineLlamaserver.select()(getState()).data,
  read: (dispatch) =>
    dispatch(coreApi.endpoints.getConfigEngineLlamaserver.initiate(undefined, { subscribe: false })).unwrap(),
  remember: async (dispatch, entry) => {
    await dispatch(coreApi.util.upsertQueryData('getConfigEngineLlamaserver', undefined, entry))
  },
  put: (dispatch, body) =>
    dispatch(coreApi.endpoints.putConfigEngineLlamaserver.initiate({ body }, { track: false })).unwrap()
}

const llamacppSection: ConfigSectionWriter<LlamaCppSettings, GetConfigProviderLlamacppApiResponse> = {
  name: 'provider.llamacpp',
  cached: (getState) => coreApi.endpoints.getConfigProviderLlamacpp.select()(getState()).data,
  read: (dispatch) =>
    dispatch(coreApi.endpoints.getConfigProviderLlamacpp.initiate(undefined, { subscribe: false })).unwrap(),
  remember: async (dispatch, entry) => {
    await dispatch(coreApi.util.upsertQueryData('getConfigProviderLlamacpp', undefined, entry))
  },
  put: (dispatch, body) =>
    dispatch(coreApi.endpoints.putConfigProviderLlamacpp.initiate({ body }, { track: false })).unwrap()
}

/** What the window may change in engine.llamaserver: `path` only back to null (decision 2). */
export type EngineChange = Partial<Pick<LlamaServerSettings, 'build'>> & { path?: null }

/** What the window may change in provider.llamacpp: `modelsDir` only back to null; `options` replaces the map. */
export type LlamacppChange = Partial<
  Pick<LlamaCppSettings, 'embeddingModel' | 'idleUnloadMinutes' | 'options'>
> & {
  modelsDir?: null
}

/** One section as a screen sees it. */
export interface SectionSettings<V, E, C> {
  /** core's value; the section's defaults until core has answered once (decision 36). */
  value: V
  /** What core really uses; null until it has answered. */
  effective: E | null
  update(change: C): Promise<void>
}

type Thunk = (dispatch: AppDispatch, getState: () => RootState) => Promise<void>

/** Queues the change on the section; rejects with an Error whose message is failureReason's text. */
function updateSection<V extends object, E extends ConfigEntry<V>>(
  section: ConfigSectionWriter<V, E>,
  change: Partial<V>
): Thunk {
  return async (dispatch, getState) => {
    try {
      await enqueueConfigWrite(section, change, dispatch, getState)
    } catch (error) {
      throw new Error(failureReason(error), { cause: error })
    }
  }
}

export function updateEngine(change: EngineChange): Thunk {
  return updateSection(engineSection, change)
}

export function updateLlamacpp(change: LlamacppChange): Thunk {
  return updateSection(llamacppSection, change)
}
