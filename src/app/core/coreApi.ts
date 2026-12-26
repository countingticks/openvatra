// The generated client as the app uses it. The event stream keeps models and downloads current, so their cached
// answers stay even when no component is looking at them.
import { addTagTypes, generatedApi } from './generated'

export const coreApi = generatedApi.enhanceEndpoints({
  endpoints: {
    listModels: { keepUnusedDataFor: Infinity },
    listDownloads: { keepUnusedDataFor: Infinity },
    getData: { keepUnusedDataFor: Infinity },
    // Hugging Face answers are asked for by the user and never refetched by the event stream's invalidateAll.
    // Ten minutes, so paging back and forth within a search costs Hugging Face nothing.
    searchHf: { providesTags: [], keepUnusedDataFor: 600 },
    listHfFiles: { providesTags: [] },
    // No list has a temporary chat.
    deleteTemporaryChats: { invalidatesTags: [] },
    // A removed model can be a catalog entry's file: the catalog's "installed" flag changes with it.
    removeModel: { invalidatesTags: ['models', 'catalog'] },
    // The answer already is the new entry, and the write queue puts it in the cache.
    putConfigEngineLlamaserver: { invalidatesTags: [] },
    putConfigProviderLlamacpp: { invalidatesTags: [] },
    putConfigChat: { invalidatesTags: [] },
    // The globe reads GET /api/search, which mirrors this section.
    putConfigSearch: { invalidatesTags: ['search'] },
    // The Local API rows read GET /api/api (listening, error), which follows this section.
    putConfigApi: { invalidatesTags: ['api'] }
  }
})

export const allTags: readonly (typeof addTagTypes)[number][] = addTagTypes
