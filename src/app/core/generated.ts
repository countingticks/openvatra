import { emptyApi as api } from './emptyApi'
export const addTagTypes = [
  'api',
  'attachments',
  'browser',
  'catalog',
  'chats',
  'config',
  'data',
  'downloads',
  'engines',
  'events',
  'hardware',
  'hf',
  'models',
  'projects',
  'prompts',
  'runs',
  'search',
  'sources',
  'version',
  'core'
] as const
const injectedRtkApi = api
  .enhanceEndpoints({
    addTagTypes
  })
  .injectEndpoints({
    endpoints: (build) => ({
      getLocalApi: build.query<GetLocalApiApiResponse, GetLocalApiApiArg>({
        query: () => ({ url: `/api/api` }),
        providesTags: ['api']
      }),
      getLocalApiKey: build.query<GetLocalApiKeyApiResponse, GetLocalApiKeyApiArg>({
        query: () => ({ url: `/api/api/key` }),
        providesTags: ['api']
      }),
      rotateLocalApiKey: build.mutation<RotateLocalApiKeyApiResponse, RotateLocalApiKeyApiArg>({
        query: () => ({ url: `/api/api/key`, method: 'POST' }),
        invalidatesTags: ['api']
      }),
      deleteAttachment: build.mutation<DeleteAttachmentApiResponse, DeleteAttachmentApiArg>({
        query: (queryArg) => ({
          url: `/api/attachments/${encodeURIComponent(String(queryArg.id))}`,
          method: 'DELETE'
        }),
        invalidatesTags: ['attachments']
      }),
      getAttachment: build.query<GetAttachmentApiResponse, GetAttachmentApiArg>({
        query: (queryArg) => ({ url: `/api/attachments/${encodeURIComponent(String(queryArg.id))}` }),
        providesTags: ['attachments']
      }),
      stopBrowserRelay: build.mutation<StopBrowserRelayApiResponse, StopBrowserRelayApiArg>({
        query: () => ({ url: `/api/browser/relay`, method: 'DELETE' }),
        invalidatesTags: ['browser']
      }),
      startBrowserRelay: build.mutation<StartBrowserRelayApiResponse, StartBrowserRelayApiArg>({
        query: () => ({ url: `/api/browser/relay`, method: 'POST' }),
        invalidatesTags: ['browser']
      }),
      getCatalog: build.query<GetCatalogApiResponse, GetCatalogApiArg>({
        query: () => ({ url: `/api/catalog` }),
        providesTags: ['catalog']
      }),
      refreshCatalog: build.mutation<RefreshCatalogApiResponse, RefreshCatalogApiArg>({
        query: () => ({ url: `/api/catalog/refresh`, method: 'POST' }),
        invalidatesTags: ['catalog']
      }),
      removeCatalogEntry: build.mutation<RemoveCatalogEntryApiResponse, RemoveCatalogEntryApiArg>({
        query: (queryArg) => ({
          url: `/api/catalog/${encodeURIComponent(String(queryArg.id))}/remove`,
          method: 'POST'
        }),
        invalidatesTags: ['catalog']
      }),
      listChats: build.query<ListChatsApiResponse, ListChatsApiArg>({
        query: (queryArg) => ({
          url: `/api/chats`,
          params: {
            q: queryArg.q
          }
        }),
        providesTags: ['chats']
      }),
      deleteTemporaryChats: build.mutation<DeleteTemporaryChatsApiResponse, DeleteTemporaryChatsApiArg>({
        query: () => ({ url: `/api/chats/temporary`, method: 'DELETE' }),
        invalidatesTags: ['chats']
      }),
      deleteChat: build.mutation<DeleteChatApiResponse, DeleteChatApiArg>({
        query: (queryArg) => ({
          url: `/api/chats/${encodeURIComponent(String(queryArg.id))}`,
          method: 'DELETE'
        }),
        invalidatesTags: ['chats']
      }),
      getChat: build.query<GetChatApiResponse, GetChatApiArg>({
        query: (queryArg) => ({ url: `/api/chats/${encodeURIComponent(String(queryArg.id))}` }),
        providesTags: ['chats']
      }),
      updateChat: build.mutation<UpdateChatApiResponse, UpdateChatApiArg>({
        query: (queryArg) => ({
          url: `/api/chats/${encodeURIComponent(String(queryArg.id))}`,
          method: 'PATCH',
          body: queryArg.body
        }),
        invalidatesTags: ['chats']
      }),
      branchChat: build.mutation<BranchChatApiResponse, BranchChatApiArg>({
        query: (queryArg) => ({
          url: `/api/chats/${encodeURIComponent(String(queryArg.id))}/branch`,
          method: 'POST',
          body: queryArg.body
        }),
        invalidatesTags: ['chats']
      }),
      compactChat: build.mutation<CompactChatApiResponse, CompactChatApiArg>({
        query: (queryArg) => ({
          url: `/api/chats/${encodeURIComponent(String(queryArg.id))}/compact`,
          method: 'POST',
          body: queryArg.body
        }),
        invalidatesTags: ['chats']
      }),
      exportChat: build.query<ExportChatApiResponse, ExportChatApiArg>({
        query: (queryArg) => ({
          url: `/api/chats/${encodeURIComponent(String(queryArg.id))}/export`,
          params: {
            format: queryArg.format
          }
        }),
        providesTags: ['chats']
      }),
      getTranscript: build.query<GetTranscriptApiResponse, GetTranscriptApiArg>({
        query: (queryArg) => ({ url: `/api/chats/${encodeURIComponent(String(queryArg.id))}/messages` }),
        providesTags: ['chats']
      }),
      rewindChat: build.mutation<RewindChatApiResponse, RewindChatApiArg>({
        query: (queryArg) => ({
          url: `/api/chats/${encodeURIComponent(String(queryArg.id))}/rewind`,
          method: 'POST',
          body: queryArg.body
        }),
        invalidatesTags: ['chats']
      }),
      getConfig: build.query<GetConfigApiResponse, GetConfigApiArg>({
        query: () => ({ url: `/api/config` }),
        providesTags: ['config']
      }),
      getConfigApi: build.query<GetConfigApiApiResponse, GetConfigApiApiArg>({
        query: () => ({ url: `/api/config/api` }),
        providesTags: ['config']
      }),
      putConfigApi: build.mutation<PutConfigApiApiResponse, PutConfigApiApiArg>({
        query: (queryArg) => ({ url: `/api/config/api`, method: 'PUT', body: queryArg.body }),
        invalidatesTags: ['config']
      }),
      getConfigCatalog: build.query<GetConfigCatalogApiResponse, GetConfigCatalogApiArg>({
        query: () => ({ url: `/api/config/catalog` }),
        providesTags: ['config']
      }),
      putConfigCatalog: build.mutation<PutConfigCatalogApiResponse, PutConfigCatalogApiArg>({
        query: (queryArg) => ({ url: `/api/config/catalog`, method: 'PUT', body: queryArg.body }),
        invalidatesTags: ['config']
      }),
      getConfigChat: build.query<GetConfigChatApiResponse, GetConfigChatApiArg>({
        query: () => ({ url: `/api/config/chat` }),
        providesTags: ['config']
      }),
      putConfigChat: build.mutation<PutConfigChatApiResponse, PutConfigChatApiArg>({
        query: (queryArg) => ({ url: `/api/config/chat`, method: 'PUT', body: queryArg.body }),
        invalidatesTags: ['config']
      }),
      getConfigEngineLlamaserver: build.query<
        GetConfigEngineLlamaserverApiResponse,
        GetConfigEngineLlamaserverApiArg
      >({
        query: () => ({ url: `/api/config/engine.llamaserver` }),
        providesTags: ['config']
      }),
      putConfigEngineLlamaserver: build.mutation<
        PutConfigEngineLlamaserverApiResponse,
        PutConfigEngineLlamaserverApiArg
      >({
        query: (queryArg) => ({ url: `/api/config/engine.llamaserver`, method: 'PUT', body: queryArg.body }),
        invalidatesTags: ['config']
      }),
      getConfigProviderLlamacpp: build.query<
        GetConfigProviderLlamacppApiResponse,
        GetConfigProviderLlamacppApiArg
      >({
        query: () => ({ url: `/api/config/provider.llamacpp` }),
        providesTags: ['config']
      }),
      putConfigProviderLlamacpp: build.mutation<
        PutConfigProviderLlamacppApiResponse,
        PutConfigProviderLlamacppApiArg
      >({
        query: (queryArg) => ({ url: `/api/config/provider.llamacpp`, method: 'PUT', body: queryArg.body }),
        invalidatesTags: ['config']
      }),
      getConfigSearch: build.query<GetConfigSearchApiResponse, GetConfigSearchApiArg>({
        query: () => ({ url: `/api/config/search` }),
        providesTags: ['config']
      }),
      putConfigSearch: build.mutation<PutConfigSearchApiResponse, PutConfigSearchApiArg>({
        query: (queryArg) => ({ url: `/api/config/search`, method: 'PUT', body: queryArg.body }),
        invalidatesTags: ['config']
      }),
      getData: build.query<GetDataApiResponse, GetDataApiArg>({
        query: () => ({ url: `/api/data` }),
        providesTags: ['data']
      }),
      startImport: build.mutation<StartImportApiResponse, StartImportApiArg>({
        query: (queryArg) => ({ url: `/api/data/import`, method: 'POST', body: queryArg.dataFile }),
        invalidatesTags: ['data']
      }),
      cancelDataJob: build.mutation<CancelDataJobApiResponse, CancelDataJobApiArg>({
        query: () => ({ url: `/api/data/job`, method: 'DELETE' }),
        invalidatesTags: ['data']
      }),
      startRestore: build.mutation<StartRestoreApiResponse, StartRestoreApiArg>({
        query: (queryArg) => ({ url: `/api/data/restore`, method: 'POST', body: queryArg.dataFile }),
        invalidatesTags: ['data']
      }),
      confirmRestore: build.mutation<ConfirmRestoreApiResponse, ConfirmRestoreApiArg>({
        query: () => ({ url: `/api/data/restore/confirm`, method: 'POST' }),
        invalidatesTags: ['data']
      }),
      undoRestore: build.mutation<UndoRestoreApiResponse, UndoRestoreApiArg>({
        query: () => ({ url: `/api/data/restore/undo`, method: 'POST' }),
        invalidatesTags: ['data']
      }),
      dropStagedRestore: build.mutation<DropStagedRestoreApiResponse, DropStagedRestoreApiArg>({
        query: () => ({ url: `/api/data/staged`, method: 'DELETE' }),
        invalidatesTags: ['data']
      }),
      listDownloads: build.query<ListDownloadsApiResponse, ListDownloadsApiArg>({
        query: () => ({ url: `/api/downloads` }),
        providesTags: ['downloads']
      }),
      startDownload: build.mutation<StartDownloadApiResponse, StartDownloadApiArg>({
        query: (queryArg) => ({ url: `/api/downloads`, method: 'POST', body: queryArg.startDownload }),
        invalidatesTags: ['downloads']
      }),
      cancelDownload: build.mutation<CancelDownloadApiResponse, CancelDownloadApiArg>({
        query: (queryArg) => ({
          url: `/api/downloads/${encodeURIComponent(String(queryArg.id))}`,
          method: 'DELETE'
        }),
        invalidatesTags: ['downloads']
      }),
      pauseDownload: build.mutation<PauseDownloadApiResponse, PauseDownloadApiArg>({
        query: (queryArg) => ({
          url: `/api/downloads/${encodeURIComponent(String(queryArg.id))}/pause`,
          method: 'POST'
        }),
        invalidatesTags: ['downloads']
      }),
      resumeDownload: build.mutation<ResumeDownloadApiResponse, ResumeDownloadApiArg>({
        query: (queryArg) => ({
          url: `/api/downloads/${encodeURIComponent(String(queryArg.id))}/resume`,
          method: 'POST'
        }),
        invalidatesTags: ['downloads']
      }),
      getEngines: build.query<GetEnginesApiResponse, GetEnginesApiArg>({
        query: () => ({ url: `/api/engines` }),
        providesTags: ['engines']
      }),
      streamEvents: build.query<StreamEventsApiResponse, StreamEventsApiArg>({
        query: (queryArg) => ({
          url: `/api/events`,
          params: {
            after: queryArg.after,
            stream: queryArg.stream,
            log: queryArg.log
          }
        }),
        providesTags: ['events']
      }),
      getHardware: build.query<GetHardwareApiResponse, GetHardwareApiArg>({
        query: () => ({ url: `/api/hardware` }),
        providesTags: ['hardware']
      }),
      refreshHardware: build.mutation<RefreshHardwareApiResponse, RefreshHardwareApiArg>({
        query: () => ({ url: `/api/hardware/refresh`, method: 'POST' }),
        invalidatesTags: ['hardware']
      }),
      getHf: build.query<GetHfApiResponse, GetHfApiArg>({
        query: () => ({ url: `/api/hf` }),
        providesTags: ['hf']
      }),
      listHfFiles: build.query<ListHfFilesApiResponse, ListHfFilesApiArg>({
        query: (queryArg) => ({
          url: `/api/hf/repos/${encodeURIComponent(String(queryArg.owner))}/${encodeURIComponent(String(queryArg.name))}/files`
        }),
        providesTags: ['hf']
      }),
      searchHf: build.query<SearchHfApiResponse, SearchHfApiArg>({
        query: (queryArg) => ({
          url: `/api/hf/search`,
          params: {
            q: queryArg.q,
            sort: queryArg.sort,
            page: queryArg.page
          }
        }),
        providesTags: ['hf']
      }),
      deleteHfToken: build.mutation<DeleteHfTokenApiResponse, DeleteHfTokenApiArg>({
        query: () => ({ url: `/api/hf/token`, method: 'DELETE' }),
        invalidatesTags: ['hf']
      }),
      setHfToken: build.mutation<SetHfTokenApiResponse, SetHfTokenApiArg>({
        query: (queryArg) => ({ url: `/api/hf/token`, method: 'PUT', body: queryArg.hfTokenBody }),
        invalidatesTags: ['hf']
      }),
      listModels: build.query<ListModelsApiResponse, ListModelsApiArg>({
        query: () => ({ url: `/api/models` }),
        providesTags: ['models']
      }),
      refreshModels: build.mutation<RefreshModelsApiResponse, RefreshModelsApiArg>({
        query: () => ({ url: `/api/models/refresh`, method: 'POST' }),
        invalidatesTags: ['models']
      }),
      getModelFit: build.query<GetModelFitApiResponse, GetModelFitApiArg>({
        query: (queryArg) => ({
          url: `/api/models/${encodeURIComponent(String(queryArg.id))}/fit`,
          params: {
            context: queryArg.context,
            placement: queryArg.placement,
            kvCache: queryArg.kvCache
          }
        }),
        providesTags: ['models']
      }),
      loadModel: build.mutation<LoadModelApiResponse, LoadModelApiArg>({
        query: (queryArg) => ({
          url: `/api/models/${encodeURIComponent(String(queryArg.id))}/load`,
          method: 'POST'
        }),
        invalidatesTags: ['models']
      }),
      removeModel: build.mutation<RemoveModelApiResponse, RemoveModelApiArg>({
        query: (queryArg) => ({
          url: `/api/models/${encodeURIComponent(String(queryArg.id))}/remove`,
          method: 'POST'
        }),
        invalidatesTags: ['models']
      }),
      unloadModel: build.mutation<UnloadModelApiResponse, UnloadModelApiArg>({
        query: (queryArg) => ({
          url: `/api/models/${encodeURIComponent(String(queryArg.id))}/unload`,
          method: 'POST'
        }),
        invalidatesTags: ['models']
      }),
      listProjects: build.query<ListProjectsApiResponse, ListProjectsApiArg>({
        query: () => ({ url: `/api/projects` }),
        providesTags: ['projects']
      }),
      createProject: build.mutation<CreateProjectApiResponse, CreateProjectApiArg>({
        query: (queryArg) => ({ url: `/api/projects`, method: 'POST', body: queryArg.createProject }),
        invalidatesTags: ['projects']
      }),
      deleteProject: build.mutation<DeleteProjectApiResponse, DeleteProjectApiArg>({
        query: (queryArg) => ({
          url: `/api/projects/${encodeURIComponent(String(queryArg.id))}`,
          method: 'DELETE'
        }),
        invalidatesTags: ['projects']
      }),
      getProject: build.query<GetProjectApiResponse, GetProjectApiArg>({
        query: (queryArg) => ({ url: `/api/projects/${encodeURIComponent(String(queryArg.id))}` }),
        providesTags: ['projects']
      }),
      updateProject: build.mutation<UpdateProjectApiResponse, UpdateProjectApiArg>({
        query: (queryArg) => ({
          url: `/api/projects/${encodeURIComponent(String(queryArg.id))}`,
          method: 'PATCH',
          body: queryArg.body
        }),
        invalidatesTags: ['projects']
      }),
      listProjectFiles: build.query<ListProjectFilesApiResponse, ListProjectFilesApiArg>({
        query: (queryArg) => ({ url: `/api/projects/${encodeURIComponent(String(queryArg.id))}/files` }),
        providesTags: ['projects']
      }),
      removeProjectFile: build.mutation<RemoveProjectFileApiResponse, RemoveProjectFileApiArg>({
        query: (queryArg) => ({
          url: `/api/projects/${encodeURIComponent(String(queryArg.id))}/files/${encodeURIComponent(String(queryArg.fileId))}`,
          method: 'DELETE'
        }),
        invalidatesTags: ['projects']
      }),
      listPrompts: build.query<ListPromptsApiResponse, ListPromptsApiArg>({
        query: () => ({ url: `/api/prompts` }),
        providesTags: ['prompts']
      }),
      createPrompt: build.mutation<CreatePromptApiResponse, CreatePromptApiArg>({
        query: (queryArg) => ({ url: `/api/prompts`, method: 'POST', body: queryArg.createPrompt }),
        invalidatesTags: ['prompts']
      }),
      deletePrompt: build.mutation<DeletePromptApiResponse, DeletePromptApiArg>({
        query: (queryArg) => ({
          url: `/api/prompts/${encodeURIComponent(String(queryArg.name))}`,
          method: 'DELETE'
        }),
        invalidatesTags: ['prompts']
      }),
      updatePrompt: build.mutation<UpdatePromptApiResponse, UpdatePromptApiArg>({
        query: (queryArg) => ({
          url: `/api/prompts/${encodeURIComponent(String(queryArg.name))}`,
          method: 'PUT',
          body: queryArg.body
        }),
        invalidatesTags: ['prompts']
      }),
      startRun: build.mutation<StartRunApiResponse, StartRunApiArg>({
        query: (queryArg) => ({ url: `/api/runs`, method: 'POST', body: queryArg.startRun }),
        invalidatesTags: ['runs']
      }),
      getRun: build.query<GetRunApiResponse, GetRunApiArg>({
        query: (queryArg) => ({ url: `/api/runs/${encodeURIComponent(String(queryArg.id))}` }),
        providesTags: ['runs']
      }),
      resumeRun: build.mutation<ResumeRunApiResponse, ResumeRunApiArg>({
        query: (queryArg) => ({
          url: `/api/runs/${encodeURIComponent(String(queryArg.id))}/resume`,
          method: 'POST'
        }),
        invalidatesTags: ['runs']
      }),
      stopRun: build.mutation<StopRunApiResponse, StopRunApiArg>({
        query: (queryArg) => ({
          url: `/api/runs/${encodeURIComponent(String(queryArg.id))}/stop`,
          method: 'POST'
        }),
        invalidatesTags: ['runs']
      }),
      getSearch: build.query<GetSearchApiResponse, GetSearchApiArg>({
        query: () => ({ url: `/api/search` }),
        providesTags: ['search']
      }),
      deleteSearchKey: build.mutation<DeleteSearchKeyApiResponse, DeleteSearchKeyApiArg>({
        query: (queryArg) => ({
          url: `/api/search/keys/${encodeURIComponent(String(queryArg.provider))}`,
          method: 'DELETE'
        }),
        invalidatesTags: ['search']
      }),
      setSearchKey: build.mutation<SetSearchKeyApiResponse, SetSearchKeyApiArg>({
        query: (queryArg) => ({
          url: `/api/search/keys/${encodeURIComponent(String(queryArg.provider))}`,
          method: 'PUT',
          body: queryArg.body
        }),
        invalidatesTags: ['search']
      }),
      testSearch: build.mutation<TestSearchApiResponse, TestSearchApiArg>({
        query: () => ({ url: `/api/search/test`, method: 'POST' }),
        invalidatesTags: ['search']
      }),
      getSource: build.query<GetSourceApiResponse, GetSourceApiArg>({
        query: (queryArg) => ({ url: `/api/sources/${encodeURIComponent(String(queryArg.id))}` }),
        providesTags: ['sources']
      }),
      getVersion: build.query<GetVersionApiResponse, GetVersionApiArg>({
        query: () => ({ url: `/api/version` }),
        providesTags: ['version']
      }),
      health: build.query<HealthApiResponse, HealthApiArg>({
        query: () => ({ url: `/health` }),
        providesTags: ['core']
      })
    }),
    overrideExisting: false
  })
export { injectedRtkApi as generatedApi }
export type GetLocalApiApiResponse = /** status 200 OK */ LocalApiStatus
export type GetLocalApiApiArg = void
export type GetLocalApiKeyApiResponse = /** status 200 OK */ LocalApiKeyBody
export type GetLocalApiKeyApiArg = void
export type RotateLocalApiKeyApiResponse = /** status 200 OK */ LocalApiKeyBody
export type RotateLocalApiKeyApiArg = void
export type DeleteAttachmentApiResponse = unknown
export type DeleteAttachmentApiArg = {
  id: string
}
export type GetAttachmentApiResponse = /** status 200 OK */ Attachment
export type GetAttachmentApiArg = {
  id: string
}
export type StopBrowserRelayApiResponse = unknown
export type StopBrowserRelayApiArg = void
export type StartBrowserRelayApiResponse = /** status 200 OK */ BrowserRelay
export type StartBrowserRelayApiArg = void
export type GetCatalogApiResponse = /** status 200 OK */ View
export type GetCatalogApiArg = void
export type RefreshCatalogApiResponse = /** status 200 OK */ RefreshResult
export type RefreshCatalogApiArg = void
export type RemoveCatalogEntryApiResponse = unknown
export type RemoveCatalogEntryApiArg = {
  id: string
}
export type ListChatsApiResponse = /** status 200 OK */ ChatList
export type ListChatsApiArg = {
  q?: string
}
export type DeleteTemporaryChatsApiResponse = unknown
export type DeleteTemporaryChatsApiArg = void
export type DeleteChatApiResponse = unknown
export type DeleteChatApiArg = {
  id: string
}
export type GetChatApiResponse = /** status 200 OK */ ChatBody
export type GetChatApiArg = {
  id: string
}
export type UpdateChatApiResponse = /** status 200 OK */ ChatBody
export type UpdateChatApiArg = {
  id: string
  body: {
    archived?: boolean | null
    model?: string | null
    /** the full set; the same set again writes nothing */
    options?: ChatOptions | null
    pinned?: boolean | null
    /** empty = out of its project */
    projectId?: string | null
    /** only false: keep a temporary chat */
    temporary?: boolean | null
    title?: string | null
  }
}
export type BranchChatApiResponse = /** status 201 Created */ Branched
export type BranchChatApiArg = {
  id: string
  body: {
    /** the answer to branch from; left out = the newest answer that can be branched */
    seq?: number
  }
}
export type CompactChatApiResponse = /** status 202 Accepted */ RunRef
export type CompactChatApiArg = {
  id: string
  body: {
    /** what the summary should keep; at most 1,000 characters */
    focus?: string
  }
}
export type ExportChatApiResponse = /** status 200 OK */ string
export type ExportChatApiArg = {
  id: string
  format?: 'md' | 'json'
}
export type GetTranscriptApiResponse = /** status 200 OK */ Transcript
export type GetTranscriptApiArg = {
  id: string
}
export type RewindChatApiResponse = /** status 200 OK */ Rewound
export type RewindChatApiArg = {
  id: string
  body: {
    /** the run to go back to; it and every later run are retracted */
    runId: string
  }
}
export type GetConfigApiResponse = /** status 200 OK */ ConfigAll
export type GetConfigApiArg = void
export type GetConfigApiApiResponse = /** status 200 OK */ {
  rev: number
  value: LocalApiSettings
}
export type GetConfigApiApiArg = void
export type PutConfigApiApiResponse = /** status 200 OK */ {
  rev: number
  value: LocalApiSettings
}
export type PutConfigApiApiArg = {
  body: {
    rev: number
    value: LocalApiSettings
  }
}
export type GetConfigCatalogApiResponse = /** status 200 OK */ {
  rev: number
  value: CatalogSettings
}
export type GetConfigCatalogApiArg = void
export type PutConfigCatalogApiResponse = /** status 200 OK */ {
  rev: number
  value: CatalogSettings
}
export type PutConfigCatalogApiArg = {
  body: {
    rev: number
    value: CatalogSettings
  }
}
export type GetConfigChatApiResponse = /** status 200 OK */ {
  rev: number
  value: Settings
}
export type GetConfigChatApiArg = void
export type PutConfigChatApiResponse = /** status 200 OK */ {
  rev: number
  value: Settings
}
export type PutConfigChatApiArg = {
  body: {
    rev: number
    value: Settings
  }
}
export type GetConfigEngineLlamaserverApiResponse = /** status 200 OK */ {
  effective?: LlamaServerEffective
  rev: number
  value: LlamaServerSettings
}
export type GetConfigEngineLlamaserverApiArg = void
export type PutConfigEngineLlamaserverApiResponse = /** status 200 OK */ {
  effective?: LlamaServerEffective
  rev: number
  value: LlamaServerSettings
}
export type PutConfigEngineLlamaserverApiArg = {
  body: {
    rev: number
    value: LlamaServerSettings
  }
}
export type GetConfigProviderLlamacppApiResponse = /** status 200 OK */ {
  effective?: LlamaCppEffective
  rev: number
  value: LlamaCppSettings
}
export type GetConfigProviderLlamacppApiArg = void
export type PutConfigProviderLlamacppApiResponse = /** status 200 OK */ {
  effective?: LlamaCppEffective
  rev: number
  value: LlamaCppSettings
}
export type PutConfigProviderLlamacppApiArg = {
  body: {
    rev: number
    value: LlamaCppSettings
  }
}
export type GetConfigSearchApiResponse = /** status 200 OK */ {
  rev: number
  value: SearchSettings
}
export type GetConfigSearchApiArg = void
export type PutConfigSearchApiResponse = /** status 200 OK */ {
  rev: number
  value: SearchSettings
}
export type PutConfigSearchApiArg = {
  body: {
    rev: number
    value: SearchSettings
  }
}
export type GetDataApiResponse = /** status 200 OK */ DataBody
export type GetDataApiArg = void
export type StartImportApiResponse = /** status 202 Accepted */ StatusBody
export type StartImportApiArg = {
  dataFile: DataFile
}
export type CancelDataJobApiResponse = unknown
export type CancelDataJobApiArg = void
export type StartRestoreApiResponse = /** status 202 Accepted */ StatusBody
export type StartRestoreApiArg = {
  dataFile: DataFile
}
export type ConfirmRestoreApiResponse = unknown
export type ConfirmRestoreApiArg = void
export type UndoRestoreApiResponse = unknown
export type UndoRestoreApiArg = void
export type DropStagedRestoreApiResponse = unknown
export type DropStagedRestoreApiArg = void
export type ListDownloadsApiResponse = /** status 200 OK */ DownloadsBody
export type ListDownloadsApiArg = void
export type StartDownloadApiResponse = /** status 202 Accepted */ StatusBody
export type StartDownloadApiArg = {
  startDownload: StartDownload
}
export type CancelDownloadApiResponse = /** status 202 Accepted */ StatusBody
export type CancelDownloadApiArg = {
  id: string
}
export type PauseDownloadApiResponse = /** status 202 Accepted */ StatusBody
export type PauseDownloadApiArg = {
  id: string
}
export type ResumeDownloadApiResponse = /** status 202 Accepted */ StatusBody
export type ResumeDownloadApiArg = {
  id: string
}
export type GetEnginesApiResponse = /** status 200 OK */ EnginesBody
export type GetEnginesApiArg = void
export type StreamEventsApiResponse = /** status 200 OK */ Hello | Event
export type StreamEventsApiArg = {
  after?: number | null
  stream?: string
  log?: string
}
export type GetHardwareApiResponse = /** status 200 OK */ Report
export type GetHardwareApiArg = void
export type RefreshHardwareApiResponse = /** status 200 OK */ Report
export type RefreshHardwareApiArg = void
export type GetHfApiResponse = /** status 200 OK */ HfStatus
export type GetHfApiArg = void
export type ListHfFilesApiResponse = /** status 200 OK */ Listing
export type ListHfFilesApiArg = {
  owner: string
  name: string
}
export type SearchHfApiResponse = /** status 200 OK */ HfSearchBody
export type SearchHfApiArg = {
  q?: string
  sort?: 'trending' | 'downloads' | 'newest'
  page?: number
}
export type DeleteHfTokenApiResponse = unknown
export type DeleteHfTokenApiArg = void
export type SetHfTokenApiResponse = unknown
export type SetHfTokenApiArg = {
  hfTokenBody: HfTokenBody
}
export type ListModelsApiResponse = /** status 200 OK */ StateBody
export type ListModelsApiArg = void
export type RefreshModelsApiResponse = /** status 202 Accepted */ StatusBody
export type RefreshModelsApiArg = void
export type GetModelFitApiResponse = /** status 200 OK */ Choice
export type GetModelFitApiArg = {
  id: string
  context?: string
  placement?: string
  kvCache?: string
}
export type LoadModelApiResponse = /** status 200 OK */ StatusBody
export type LoadModelApiArg = {
  id: string
}
export type RemoveModelApiResponse = unknown
export type RemoveModelApiArg = {
  id: string
}
export type UnloadModelApiResponse = /** status 202 Accepted */ StatusBody
export type UnloadModelApiArg = {
  id: string
}
export type ListProjectsApiResponse = /** status 200 OK */ ProjectList
export type ListProjectsApiArg = void
export type CreateProjectApiResponse = /** status 201 Created */ ProjectBody
export type CreateProjectApiArg = {
  createProject: CreateProject
}
export type DeleteProjectApiResponse = unknown
export type DeleteProjectApiArg = {
  id: string
}
export type GetProjectApiResponse = /** status 200 OK */ ProjectBody
export type GetProjectApiArg = {
  id: string
}
export type UpdateProjectApiResponse = /** status 200 OK */ ProjectBody
export type UpdateProjectApiArg = {
  id: string
  body: {
    /** at most 4,000 characters */
    instructions?: string | null
    name?: string | null
  }
}
export type ListProjectFilesApiResponse = /** status 200 OK */ ProjectFiles
export type ListProjectFilesApiArg = {
  id: string
}
export type RemoveProjectFileApiResponse = unknown
export type RemoveProjectFileApiArg = {
  id: string
  fileId: string
}
export type ListPromptsApiResponse = /** status 200 OK */ PromptList
export type ListPromptsApiArg = void
export type CreatePromptApiResponse = /** status 201 Created */ PromptItem
export type CreatePromptApiArg = {
  createPrompt: CreatePrompt
}
export type DeletePromptApiResponse = unknown
export type DeletePromptApiArg = {
  name: string
}
export type UpdatePromptApiResponse = /** status 200 OK */ PromptItem
export type UpdatePromptApiArg = {
  name: string
  body: {
    /** at most 20,000 characters, a persona's 4,000 */
    body: string
    /** at most 120 characters on one line */
    description: string
    /** another name renames the prompt */
    name: string
    persona: boolean
  }
}
export type StartRunApiResponse = /** status 202 Accepted */ RunRef
export type StartRunApiArg = {
  startRun: StartRun
}
export type GetRunApiResponse = /** status 200 OK */ RunSnapshot
export type GetRunApiArg = {
  id: string
}
export type ResumeRunApiResponse = unknown
export type ResumeRunApiArg = {
  id: string
}
export type StopRunApiResponse = unknown
export type StopRunApiArg = {
  id: string
}
export type GetSearchApiResponse = /** status 200 OK */ SearchStatus
export type GetSearchApiArg = void
export type DeleteSearchKeyApiResponse = unknown
export type DeleteSearchKeyApiArg = {
  provider: 'brave' | 'google' | 'tavily'
}
export type SetSearchKeyApiResponse = unknown
export type SetSearchKeyApiArg = {
  provider: 'brave' | 'google' | 'tavily'
  body: {
    /** the provider's API key; 1 to 200 printable characters once trimmed */
    key: string
  }
}
export type TestSearchApiResponse = /** status 200 OK */ SearchTestResult
export type TestSearchApiArg = void
export type GetSourceApiResponse = /** status 200 OK */ Source
export type GetSourceApiArg = {
  id: string
}
export type GetVersionApiResponse = /** status 200 OK */ VersionBody
export type GetVersionApiArg = void
export type HealthApiResponse = /** status 200 OK */ StatusBody
export type HealthApiArg = void
export type LocalApiStatus = {
  enabled: boolean
  /** why it is on but not listening */
  error?: string
  keySet: boolean
  listening: boolean
  port: number
}
export type ErrorBody = {
  /** 409 config_conflict only: the section as it is now */
  current?: any
  error: string
  message: string
}
export type LocalApiKeyBody = {
  /** the local API key; send it as Authorization: Bearer on 127.0.0.1:<port> */
  key: string
}
export type Attachment = {
  id: string
  kind: 'text' | 'image'
  mime: string
  name: string
  /** bytes as uploaded */
  size: number
  /** estimated tokens of its block in the prompt */
  tokens: number
}
export type BrowserRelay = {
  /** the relay's proxy password, new with every start; any user name goes with it */
  password: string
  /** the relay's port on 127.0.0.1 */
  port: number
}
export type File = {
  name: string
  sha256: string
  sizeBytes: number
}
export type Item = {
  baseUrl?: string
  diskShortBytes: number
  files: File[]
  fit: 'fits' | 'slower' | 'tooBig'
  id: string
  installed: boolean
  licence: string
  name: string
  needsGB: number
  rank: number
  repo: string
  revision: string
  summary: string
  tags: string[]
}
export type View = {
  diskFreeBytes: number | null
  entries: Item[]
  recommended: string | null
}
export type RefreshResult = {
  updated: boolean
  /** the list in use after the check */
  version: number
}
export type ActiveRun = {
  id: string
  state: 'queued' | 'running' | 'interrupted'
}
export type BranchedFrom = {
  chatId: string
  /** null once the source chat is deleted */
  title: string | null
}
export type ChatSampling = {
  /** the longest answer in tokens, thinking included */
  maxTokens?: number | null
  minP?: number | null
  repeatPenalty?: number | null
  /** absent = a new one for each answer */
  seed?: number | null
  temperature?: number | null
  topK?: number | null
  topP?: number | null
}
export type ChatOptions = {
  effort: 'low' | 'medium' | 'high' | 'xhigh' | 'max'
  /** this chat's instructions, at most 4,000 characters once trimmed */
  instructions: string
  /** the name of the persona this chat answers as; absent = none. One that doesn't exist is ignored */
  persona?: string
  preset: 'default' | 'precise' | 'creative' | 'custom'
  /** used while preset is custom; an absent field is the model's own */
  sampling?: ChatSampling | null
  /** search the web before each answer */
  search?: boolean
  thinking: boolean
}
export type SnippetPart = {
  match: boolean
  text: string
}
export type ChatItem = {
  activeRun?: ActiveRun | null
  /** Unix ms; absent = not archived */
  archivedAt?: number
  /** the chat this one was branched from */
  branchedFrom?: BranchedFrom | null
  id: string
  model: string
  /** getChat and updateChat only */
  options?: ChatOptions | null
  /** Unix ms; absent = not pinned */
  pinnedAt?: number
  /** the project it is in; absent = none */
  projectId?: string
  /** search only: the best matching message */
  snippet?: SnippetPart[]
  /** true until it is kept; no list or search has such a chat */
  temporary?: boolean
  title: string
  titleSource: 'auto' | 'user'
  /** Unix ms */
  updatedAt: number
}
export type ChatList = {
  chats: ChatItem[]
  seq: number
}
export type ChatBody = {
  chat: ChatItem
  seq: number
}
export type Branched = {
  chatId: string
  /** read the new chat's events on /api/events from after this seq */
  seq: number
}
export type RunRef = {
  chatId: string
  runId: string
  /** read the run's events on /api/events from after this seq */
  seq: number
}
export type RunError = {
  code: string
  message: string
}
export type RunSnapshot = {
  /** compact: a compact-only run */
  action?: 'compact'
  chatId: string
  error?: RunError | null
  id: string
  model: string
  profile: string
  seq: number
  state: 'queued' | 'running' | 'interrupted' | 'done' | 'stopped' | 'failed'
}
export type ContextParts = {
  files: number
  messageCount: number
  /** the summary of earlier messages included */
  messages: number
  search: number
  system: number
}
export type ContextUse = {
  /** may sum to a little more or less than used: used is the estimate */
  parts: ContextParts
  /** 0 when the chat's model is not installed */
  size: number
  used: number
}
export type AnswerLink = {
  /** the passage in the file's text; absent = 0 */
  at?: number
  attachmentId?: string
  /** in the answer's text, in UTF-16 units like every place here */
  from: number
  len?: number
  /** in a PDF; absent = no pages */
  page?: number
  /** the web source: SearchSource.n of the answer's search */
  source?: number
  /** the passage, from the line closest to the stretch on */
  text: string
  to: number
}
export type SearchSource = {
  /** the page's text was read, not only its snippet */
  fetched: boolean
  n: number
  snippet: string
  title: string
  url: string
}
export type WebSearch = {
  /** why the search failed, one sentence; the answer went ahead without it */
  failed?: string
  /** the answer's sentences carry its sources, so no list is shown */
  linked?: boolean
  queries: string[]
  sources: SearchSource[]
}
export type MessagePart = {
  /** an attachment part's file */
  attachment?: Attachment | null
  kind: 'text' | 'reasoning' | 'quote' | 'attachment' | 'search'
  /** a quote part's reply */
  reply?: string
  /** a search part's outcome */
  search?: WebSearch | null
  text: string
}
export type Quote = {
  /** the user's reply to it, at most 4,000 characters once trimmed */
  reply?: string
  /** the quoted text, 1 to 4,000 characters once trimmed */
  text: string
}
export type MessageStats = {
  answerTokens: number
  /** prompt tokens the model server reused instead of reading them again */
  cachedPromptTokens?: number
  /** the answer ended because the model's context was full, thinking included */
  contextFull?: boolean
  contextSize: number
  durationMs: number
  exact: boolean
  /** estimated tokens of the attached files' passages in this answer's prompt */
  fileTokens?: number
  firstTokenMs: number
  /** the model repeated itself; the repeats were cut and it was asked once more to go on */
  looped?: boolean
  /** estimated tokens of the project's files' passages in this answer's prompt */
  projectTokens?: number
  promptTokens: number
  reasoningMs: number
  /** estimated tokens of the earlier messages recalled into this answer's prompt */
  recallTokens?: number
  /** estimated tokens of the web results in this answer's prompt */
  searchTokens?: number
  /** ids of the attached files searched for this answer, not sent whole */
  searchedFiles?: string[]
  tokensPerSecond: number
  /** the answer reached the longest length the chat allows, thinking included */
  truncated?: boolean
}
export type TranscriptItem = {
  /** input: its files */
  attachments?: Attachment[]
  /** compact */
  compactState?: 'pending' | 'done' | 'failed' | 'skipped'
  /** compact: why it failed */
  error?: RunError | null
  failed?: boolean
  /** summary: the first message it did not summarise */
  firstKeptSeq?: number
  /** summary: the focus it was asked for */
  focus?: string
  kind: 'input' | 'answer' | 'summary' | 'compact'
  /** answer: its stretches that are close to a passage of its files or web pages */
  links?: AnswerLink[]
  /** the answer was cut off by a stop or a failure */
  partial?: boolean
  /** answer */
  parts?: MessagePart[]
  /** input: its quotes, each with an optional reply */
  quotes?: Quote[]
  runId: string
  /** answer: the web search it was given */
  search?: WebSearch | null
  seq: number
  /** answer */
  stats?: MessageStats | null
  /** input and summary; compact: its focus */
  text?: string
  /** Unix ms when the message was written */
  time: number
  /** summary */
  tokensAfter?: number
  /** summary */
  tokensBefore?: number
}
export type Transcript = {
  activeRun?: RunSnapshot | null
  context: ContextUse
  items: TranscriptItem[]
  runs: RunSnapshot[]
  seq: number
}
export type Rewound = {
  /** the first input's files, for the message box */
  attachments?: Attachment[]
  /** the first input's quotes, each with its reply, for the message box */
  quotes?: Quote[]
  /** the last turn.retracted's seq */
  seq: number
  /** the run's first input, for the message box */
  text: string
}
export type SectionEntry = {
  effective?: any
  rev: number
  value: any
}
export type ConfigAll = {
  sections: {
    [key: string]: SectionEntry
  }
}
export type LocalApiSettings = {
  enabled: boolean
  /** 1024 to 65535; default 11435 */
  port: number
}
export type CatalogSettings = {
  /** check once a day for a newer signed list */
  autoRefresh: boolean
}
export type LastOptions = {
  effort: 'low' | 'medium' | 'high' | 'xhigh' | 'max'
  preset: 'default' | 'precise' | 'creative' | 'custom'
  /** used while preset is custom; an absent field is the model's own */
  sampling?: ChatSampling | null
  /** search the web before each answer */
  search?: boolean
  thinking: boolean
}
export type Style = {
  preset: 'default' | 'precise' | 'creative' | 'custom'
  /** used while preset is custom; an absent field is the model's own */
  sampling?: ChatSampling | null
}
export type Settings = {
  /** the effort last chosen for each model, by model id; a model not listed starts at medium */
  efforts?: {
    [key: string]: string
  }
  /** added to every chat's system prompt, at most 4,000 characters */
  instructions: string
  lastModel: string | null
  /** what a new chat's options start from, except the effort and the style, which are the model's; null = the defaults */
  lastOptions: LastOptions | null
  /** the style last chosen for each model, by model id; a model not listed starts at default */
  styles?: {
    [key: string]: Style
  }
}
export type LlamaServerEffective = {
  path: string
}
export type LlamaServerSettings = {
  build: 'auto' | 'bundled' | 'cuda'
  path: string | null
}
export type LlamaCppEffective = {
  modelsDir: string
}
export type ModelOptions = {
  args?: string
  context?: number | null
  kvCache?: 'auto' | 'f16' | 'q8_0' | 'q4_0'
  name?: string
  placement?: 'auto' | 'gpu' | 'experts' | 'layers' | 'cpu'
  speculative?: 'auto' | 'off'
  thinkingBudget?: number | null
}
export type LlamaCppSettings = {
  embeddingModel: string | null
  idleUnloadMinutes: number | null
  kvDisk?: boolean
  kvDiskGiB?: number | null
  modelsDir: string | null
  options: {
    [key: string]: ModelOptions
  }
  vramHeadroomMiB?: number | null
}
export type SearchSettings = {
  /** sites whose pages searches leave out, with their subdomains, e.g. example.com; at most 200 */
  blockedDomains?: string[]
  provider: 'duckduckgo' | 'brave' | 'google' | 'tavily' | 'searxng'
  /** a proxy for searches and the pages they read, e.g. http://localhost:8080; absent = none */
  proxy?: string | null
  /** your SearXNG's address, e.g. http://localhost:8888; null = none */
  searxngUrl: string | null
}
export type ImportResult = {
  /** nothing in it that a chat could show */
  empty: number
  /** already here from an earlier import */
  existing: number
  imported: number
  unreadable: number
}
export type Job = {
  /** bytes, of total */
  done: number
  error?: RunError | null
  /** what an import that ended did, also one that was cancelled or failed */
  import?: ImportResult | null
  kind: 'backup' | 'restore' | 'import'
  state: 'running' | 'done' | 'failed' | 'cancelled'
  /** 0 = not known yet */
  total: number
}
export type Previous = {
  /** Unix ms */
  restoredAt: number
  /** Unix ms; deleted after it */
  until: number
}
export type Staged = {
  bytes: number
  chats: number
  /** Unix ms */
  createdAt: number
  files: number
  projects: number
  prompts: number
}
export type DataBody = {
  /** the current job, or the last one of this run of core; absent = none yet */
  job?: Job | null
  /** what this start of core did about a confirmed restore or undo; absent = there was none */
  lastRestore?: 'done' | 'failed'
  /** what the last restore replaced; absent = nothing to undo */
  previous?: Previous | null
  /** a checked backup that waits for the user's confirmation */
  staged?: Staged | null
}
export type StatusBody = {
  status: string
}
export type DataFile = {
  /** an absolute path that ends in .zip, or for an import also in .json; a backup replaces a file there once the new one is whole */
  path: string
}
export type DownloadItem = {
  bytes: number
  error?: string
  id: string
  name: string
  speed: number
  state: 'queued' | 'downloading' | 'verifying' | 'paused' | 'error' | 'done'
  total: number
}
export type DownloadsBody = {
  items: DownloadItem[]
}
export type HfStart = {
  quant: string
  /** owner/name */
  repo: string
}
export type StartDownload = {
  catalogId?: string
  engine?: 'cuda'
  hf?: HfStart | null
}
export type BundledEngine = {
  /** release tag of the llama.cpp build shipped with the app; null when unreadable */
  tag: string | null
}
export type EnginesBody = {
  bundled: BundledEngine
  /** ready: installed for the pinned tag; stale: only an older one; updating: an older one runs while the pinned one downloads */
  cuda: 'none' | 'ready' | 'stale' | 'updating'
  /** size of the CUDA download (both zips); 0 when there is no CUDA pin */
  cudaBytes: number
  /** why the bundled build runs instead of the CUDA one; null when it doesn't */
  fallback: string | null
  /** the build the next load starts */
  inUse: 'bundled' | 'cuda' | 'custom'
  /** its llama.cpp tag; null for a custom build or when unknown */
  inUseTag: string | null
}
export type Hello = {
  head: number
  log: string
  reset: boolean
}
export type ConfigChanged = {
  rev: number
  section: string
}
export type ConfigChangedEvent = {
  data: ConfigChanged
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'config.changed'
  v: number
}
export type Choice = {
  cacheK?: string
  cacheV?: string
  capped: boolean
  context: number
  expertLayers?: number
  fit: 'fits' | 'slower' | 'tooBig' | 'unknown'
  gpuExpertLayers?: number
  layers?: number
  placement: 'gpu' | 'experts' | 'layers' | 'cpu'
  ramBytes: number
  source: 'estimate' | 'measured' | 'unknown'
  speculativeOff?: boolean
  tokensPerSecond: number
  vramBytes: number
}
export type Memory = {
  ramBytes: number
  vramBytes: number
}
export type Sampling = {
  minP?: number | null
  repeatPenalty?: number | null
  temperature?: number | null
  topK?: number | null
  topP?: number | null
}
export type ModelSampling = {
  noThinking: Sampling
  thinking: Sampling
}
export type Thinking = {
  /** the reasoning efforts the template takes, lowest first, from low, medium, high, xhigh and max; empty when it takes none */
  efforts: string[]
  mode: 'none' | 'always' | 'toggle'
}
export type Model = {
  busy: boolean
  context: Choice | null
  error?: string
  id: string
  kind: 'chat' | 'embedding' | 'unreadable'
  /** the most context the model supports, as its file says; not what fits this PC (context) nor the stored option; null when unknown and for a model that is not a chat model */
  maxContext: number | null
  /** null unless the model is ready; measured, else the fit estimate */
  memory: Memory | null
  moe: boolean
  name: string
  projector?: string
  /** null when the file name has no quantisation label */
  quant: string | null
  /** chat models only: the sampling the model answers with by default, its arguments included; an absent value is llama.cpp's own */
  sampling?: ModelSampling | null
  sizeBytes: number
  state: 'stopped' | 'loading' | 'ready' | 'error'
  /** Code, Vision, MoE, Embeddings, in that order */
  tags: string[]
  /** chat models only: whether the chat template thinks first and the reasoning efforts it takes */
  thinking?: Thinking | null
  /** a chat model that can see images: its projector was found and is passed */
  vision?: boolean
}
export type StateBody = {
  models: Model[]
}
export type ModelStateEvent = {
  data: StateBody
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'model.state'
  v: number
}
export type DownloadProgressEvent = {
  data: DownloadsBody
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'download.progress'
  v: number
}
export type ChatCreated = {
  model: string
  profile: string
  /** not listed and not searched; deleted when the user leaves it */
  temporary?: boolean
}
export type ChatCreatedEvent = {
  data: ChatCreated
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'chat.created'
  v: number
}
export type ChatTitled = {
  source: 'auto' | 'user'
  title: string
}
export type ChatTitledEvent = {
  data: ChatTitled
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'chat.titled'
  v: number
}
export type ChatModel = {
  model: string
}
export type ChatModelEvent = {
  data: ChatModel
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'chat.model'
  v: number
}
export type ChatOptionsEvent = {
  data: ChatOptions
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'chat.options'
  v: number
}
export type ChatBranched = {
  fromChatId: string
  /** the source answer's seq */
  fromSeq: number
}
export type ChatBranchedEvent = {
  data: ChatBranched
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'chat.branched'
  v: number
}
export type TurnRetracted = {
  runId: string
}
export type TurnRetractedEvent = {
  data: TurnRetracted
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'turn.retracted'
  v: number
}
export type ChatDeleted = {
  chatId: string
}
export type ChatDeletedEvent = {
  data: ChatDeleted
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'chat.deleted'
  v: number
}
export type ChatPinned = {
  pinned: boolean
}
export type ChatPinnedEvent = {
  data: ChatPinned
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'chat.pinned'
  v: number
}
export type ChatArchived = {
  archived: boolean
}
export type ChatArchivedEvent = {
  data: ChatArchived
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'chat.archived'
  v: number
}
export type ChatProject = {
  projectId: string
}
export type ChatProjectEvent = {
  data: ChatProject
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'chat.project'
  v: number
}
export type ChatTemporary = {
  temporary: boolean
}
export type ChatTemporaryEvent = {
  data: ChatTemporary
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'chat.temporary'
  v: number
}
export type ChatsImported = {
  count: number
}
export type ChatsImportedEvent = {
  data: ChatsImported
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'chats.imported'
  v: number
}
export type ProjectCreated = {
  name: string
}
export type ProjectCreatedEvent = {
  data: ProjectCreated
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'project.created'
  v: number
}
export type ProjectUpdated = {
  instructions: string
  name: string
}
export type ProjectUpdatedEvent = {
  data: ProjectUpdated
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'project.updated'
  v: number
}
export type ProjectDeleted = {
  projectId: string
}
export type ProjectDeletedEvent = {
  data: ProjectDeleted
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'project.deleted'
  v: number
}
export type ChatContextBody = {
  chatId: string
  parts: ContextParts
  /** 0 when the chat's model is not installed */
  size: number
  used: number
}
export type ChatContextEvent = {
  data: ChatContextBody
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'chat.context'
  v: number
}
export type RunQueued = {
  /** compact: a compact-only run; absent = ask */
  action?: 'compact'
  chatId: string
  model: string
  origin: 'user' | 'branch' | 'import'
  profile: string
  requestId: string
}
export type RunQueuedEvent = {
  data: RunQueued
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'run.queued'
  v: number
}
export type InputReceived = {
  attachments?: Attachment[]
  chatId: string
  quotes?: Quote[]
  requestId: string
  /** always: search the web for it; absent = as the chat's options say */
  search?: 'always'
  text: string
}
export type InputReceivedEvent = {
  data: InputReceived
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'input.received'
  v: number
}
export type RunStarted = {
  chatId: string
}
export type RunStartedEvent = {
  data: RunStarted
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'run.started'
  v: number
}
export type RunPaused = {
  chatId: string
  reason: 'interrupted'
}
export type RunPausedEvent = {
  data: RunPaused
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'run.paused'
  v: number
}
export type RunResumed = {
  chatId: string
}
export type RunResumedEvent = {
  data: RunResumed
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'run.resumed'
  v: number
}
export type RunFinished = {
  chatId: string
  error?: RunError | null
  state: 'done' | 'stopped' | 'failed'
}
export type RunFinishedEvent = {
  data: RunFinished
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'run.finished'
  v: number
}
export type MessageDelta = {
  n: number
  text: string
}
export type MessageDeltaEvent = {
  data: MessageDelta
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'message.delta'
  v: number
}
export type ReasoningDelta = {
  n: number
  text: string
}
export type ReasoningDeltaEvent = {
  data: ReasoningDelta
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'reasoning.delta'
  v: number
}
export type PromptProgress = {
  chatId: string
  processed: number
  total: number
}
export type PromptProgressEvent = {
  data: PromptProgress
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'prompt.progress'
  v: number
}
export type MessagePartial = {
  n: number
  reasoning: string
  text: string
}
export type MessagePartialEvent = {
  data: MessagePartial
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'message.partial'
  v: number
}
export type MessageCompleted = {
  chatId: string
  model: string
  partial: boolean
  parts: MessagePart[]
  stats: MessageStats
}
export type MessageCompletedEvent = {
  data: MessageCompleted
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'message.completed'
  v: number
}
export type AnswerLinked = {
  chatId: string
  /** empty = matched without a hit */
  links: AnswerLink[]
  /** the answer's message */
  seq: number
}
export type AnswerLinkedEvent = {
  data: AnswerLinked
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'answer.linked'
  v: number
}
export type CompactionCompleted = {
  chatId: string
  firstKeptSeq: number
  /** the request's focus; absent = none */
  focus?: string
  /** the compact.requested it ends; absent = an automatic compaction */
  requestSeq?: number
  summary: string
  tokensAfter: number
  tokensBefore: number
}
export type CompactionCompletedEvent = {
  data: CompactionCompleted
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'compaction.completed'
  v: number
}
export type CompactionStarted = {
  chatId: string
}
export type CompactionStartedEvent = {
  data: CompactionStarted
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'compaction.started'
  v: number
}
export type CompactRequested = {
  chatId: string
  /** what the summary should focus on, at most 1,000 characters once trimmed */
  focus?: string
}
export type CompactRequestedEvent = {
  data: CompactRequested
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'compact.requested'
  v: number
}
export type CompactionFailed = {
  chatId: string
  error: RunError
  /** the compact.requested it ends */
  requestSeq: number
}
export type CompactionFailedEvent = {
  data: CompactionFailed
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'compaction.failed'
  v: number
}
export type CompactionSkipped = {
  chatId: string
  /** the compact.requested it ends */
  requestSeq: number
}
export type CompactionSkippedEvent = {
  data: CompactionSkipped
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'compaction.skipped'
  v: number
}
export type SearchCompleted = {
  chatId: string
  inputSeq: number
  queries: string[]
  /** the model judged the message needs nothing from the web; nothing was searched */
  skipped?: boolean
  sources: SearchSource[]
}
export type SearchCompletedEvent = {
  data: SearchCompleted
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'search.completed'
  v: number
}
export type SearchFailed = {
  chatId: string
  inputSeq: number
  queries?: string[]
  reason: string
}
export type SearchFailedEvent = {
  data: SearchFailed
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'search.failed'
  v: number
}
export type SearchProgress = {
  chatId: string
  /** reading: how many pages */
  pages?: number
  stage: 'queries' | 'searching' | 'reading'
}
export type SearchProgressEvent = {
  data: SearchProgress
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'search.progress'
  v: number
}
export type SchedWaiting = {
  runId: string
  why: string
}
export type SchedState = {
  holder?: string
  waiting: SchedWaiting[]
}
export type SchedStateEvent = {
  data: SchedState
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'sched.state'
  v: number
}
export type CatalogUpdated = {
  version: number
}
export type CatalogUpdatedEvent = {
  data: CatalogUpdated
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'catalog.updated'
  v: number
}
export type AttachmentIndexing = {
  /** passages indexed */
  done: number
  failed?: boolean
  id: string
  total: number
}
export type AttachmentIndexingEvent = {
  data: AttachmentIndexing
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'attachment.indexing'
  v: number
}
export type DataChangedEvent = {
  data: DataBody
  /** durable events only */
  seq?: number
  stream: string
  time: number
  type: 'data.changed'
  v: number
}
export type Event =
  | ConfigChangedEvent
  | ModelStateEvent
  | DownloadProgressEvent
  | ChatCreatedEvent
  | ChatTitledEvent
  | ChatModelEvent
  | ChatOptionsEvent
  | ChatBranchedEvent
  | TurnRetractedEvent
  | ChatDeletedEvent
  | ChatPinnedEvent
  | ChatArchivedEvent
  | ChatProjectEvent
  | ChatTemporaryEvent
  | ChatsImportedEvent
  | ProjectCreatedEvent
  | ProjectUpdatedEvent
  | ProjectDeletedEvent
  | ChatContextEvent
  | RunQueuedEvent
  | InputReceivedEvent
  | RunStartedEvent
  | RunPausedEvent
  | RunResumedEvent
  | RunFinishedEvent
  | MessageDeltaEvent
  | ReasoningDeltaEvent
  | PromptProgressEvent
  | MessagePartialEvent
  | MessageCompletedEvent
  | AnswerLinkedEvent
  | CompactionCompletedEvent
  | CompactionStartedEvent
  | CompactRequestedEvent
  | CompactionFailedEvent
  | CompactionSkippedEvent
  | SearchCompletedEvent
  | SearchFailedEvent
  | SearchProgressEvent
  | SchedStateEvent
  | CatalogUpdatedEvent
  | AttachmentIndexingEvent
  | DataChangedEvent
export type Gpu = {
  freeBytes: number
  name: string
  totalBytes: number
  vendor: string
}
export type Report = {
  error?: string
  gpu: Gpu | null
  ramBytes: number
}
export type HfStatus = {
  token: 'none' | 'saved'
}
export type GroupFile = {
  name: string
  sha256: string
  sizeBytes: number
}
export type Group = {
  files: GroupFile[]
  fit: 'fits' | 'slower' | 'tooBig'
  installed: boolean
  quant: string
  sizeBytes: number
}
export type Listing = {
  diskFreeBytes: number | null
  gated: boolean
  groups: Group[]
  repo: string
  revision: string
  tags: string[]
}
export type Repo = {
  downloads: number
  gated: boolean
  id: string
  likes: number
  name: string
  owner: string
  quants: number
  tags: string[]
  updatedAt: string
}
export type HfSearchBody = {
  hasMore: boolean
  page: number
  repos: Repo[]
}
export type HfTokenBody = {
  /** a Hugging Face access token; 1 to 200 printable characters once trimmed */
  token: string
}
export type ProjectItem = {
  /** Unix ms */
  createdAt: number
  id: string
  instructions: string
  name: string
}
export type ProjectList = {
  projects: ProjectItem[]
  seq: number
}
export type ProjectBody = {
  project: ProjectItem
  seq: number
}
export type CreateProject = {
  /** 1 to 80 characters on one line; no two projects share a name, whatever its case */
  name: string
}
export type ProjectFileIndex = {
  done?: number
  state: 'waiting' | 'indexing' | 'failed'
  total?: number
}
export type ProjectFile = {
  id: string
  /** absent = nothing left to index */
  index?: ProjectFileIndex | null
  kind: 'text' | 'image'
  mime: string
  name: string
  /** bytes as uploaded */
  size: number
  /** estimated tokens of its block in the prompt */
  tokens: number
}
export type ProjectFiles = {
  files: ProjectFile[]
  maxFiles: number
  /** the most the files' tokens may add up to */
  maxTokens: number
}
export type PromptProblem = {
  line?: number
  message: string
}
export type PromptItem = {
  body: string
  description: string
  name: string
  /** instructions a chat can take, not a text for the message box */
  persona: boolean
  /** why the file can't be used; absent = it can */
  problem?: PromptProblem | null
  /** Unix ms */
  updatedAt: number
}
export type PromptList = {
  prompts: PromptItem[]
}
export type CreatePrompt = {
  /** at most 20,000 characters, a persona's 4,000 */
  body: string
  /** at most 120 characters on one line */
  description: string
  /** 1 to 40 small letters, digits and hyphens, starting with a letter or digit */
  name: string
  persona: boolean
}
export type StartRun = {
  /** attachment ids from POST /api/attachments, at most 10 */
  attachments?: string[]
  /** omit to start a new chat */
  chatId?: string
  /** omit for the chat's model, or for a new chat the last one named */
  model?: string
  /** a new chat's answer options; ignored with chatId */
  options?: ChatOptions | null
  /** a new chat's project; not with chatId */
  projectId?: string
  /** what the user quoted, each with an optional reply; text may be blank when a quote has a reply */
  quotes?: Quote[]
  /** last: retract the chat's last turn and send it again (with text: edited) */
  replace?: 'last'
  /** a run id: retract that run and every later one, then send text as a new run */
  replaceFrom?: string
  /** the client's id for this send; the same id again answers the same run */
  requestId: string
  /** always: search the web for this message, whatever the chat's options say; with replace: last, for the turn's last message */
  search?: 'always'
  /** the new chat is in no list and is deleted when another one starts or core stops; not with chatId or projectId */
  temporary?: boolean
  text?: string
}
export type SearchStatus = {
  /** a key is saved for the current provider; the key itself is never returned */
  keySet: boolean
  provider: 'duckduckgo' | 'brave' | 'google' | 'tavily' | 'searxng'
  /** a search can run: the provider has the key it needs */
  ready: boolean
  searxngUrl: string | null
}
export type SearchTestResult = {
  /** one sentence for the user */
  message: string
  ok: boolean
}
export type Source = {
  id: string
  name: string
  /** where the file is; empty when that isn't known */
  path: string
  /** by path and size only; the content is checked in full when it is read */
  state: 'ok' | 'moved' | 'changed'
}
export type VersionBody = {
  api: number
  version: string
}
export const {
  useGetLocalApiQuery,
  useGetLocalApiKeyQuery,
  useRotateLocalApiKeyMutation,
  useDeleteAttachmentMutation,
  useGetAttachmentQuery,
  useStopBrowserRelayMutation,
  useStartBrowserRelayMutation,
  useGetCatalogQuery,
  useRefreshCatalogMutation,
  useRemoveCatalogEntryMutation,
  useListChatsQuery,
  useDeleteTemporaryChatsMutation,
  useDeleteChatMutation,
  useGetChatQuery,
  useUpdateChatMutation,
  useBranchChatMutation,
  useCompactChatMutation,
  useExportChatQuery,
  useGetTranscriptQuery,
  useRewindChatMutation,
  useGetConfigQuery,
  useGetConfigApiQuery,
  usePutConfigApiMutation,
  useGetConfigCatalogQuery,
  usePutConfigCatalogMutation,
  useGetConfigChatQuery,
  usePutConfigChatMutation,
  useGetConfigEngineLlamaserverQuery,
  usePutConfigEngineLlamaserverMutation,
  useGetConfigProviderLlamacppQuery,
  usePutConfigProviderLlamacppMutation,
  useGetConfigSearchQuery,
  usePutConfigSearchMutation,
  useGetDataQuery,
  useStartImportMutation,
  useCancelDataJobMutation,
  useStartRestoreMutation,
  useConfirmRestoreMutation,
  useUndoRestoreMutation,
  useDropStagedRestoreMutation,
  useListDownloadsQuery,
  useStartDownloadMutation,
  useCancelDownloadMutation,
  usePauseDownloadMutation,
  useResumeDownloadMutation,
  useGetEnginesQuery,
  useStreamEventsQuery,
  useGetHardwareQuery,
  useRefreshHardwareMutation,
  useGetHfQuery,
  useListHfFilesQuery,
  useSearchHfQuery,
  useDeleteHfTokenMutation,
  useSetHfTokenMutation,
  useListModelsQuery,
  useRefreshModelsMutation,
  useGetModelFitQuery,
  useLoadModelMutation,
  useRemoveModelMutation,
  useUnloadModelMutation,
  useListProjectsQuery,
  useCreateProjectMutation,
  useDeleteProjectMutation,
  useGetProjectQuery,
  useUpdateProjectMutation,
  useListProjectFilesQuery,
  useRemoveProjectFileMutation,
  useListPromptsQuery,
  useCreatePromptMutation,
  useDeletePromptMutation,
  useUpdatePromptMutation,
  useStartRunMutation,
  useGetRunQuery,
  useResumeRunMutation,
  useStopRunMutation,
  useGetSearchQuery,
  useDeleteSearchKeyMutation,
  useSetSearchKeyMutation,
  useTestSearchMutation,
  useGetSourceQuery,
  useGetVersionQuery,
  useHealthQuery
} = injectedRtkApi
