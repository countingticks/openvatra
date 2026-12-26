// What was typed in a prompt's editor and not saved yet (decision 344). In the store only, so it ends with the window.
import { createSlice, type PayloadAction, type WithSlice } from '@reduxjs/toolkit'
import { rootReducer, type RootState } from '@app/store/store'
import type { PromptsPage } from '@app/store/uiSlice'

export interface PromptDraft {
  name: string
  description: string
  body: string
  persona: boolean
}

export type PromptDraftKey = 'new:prompt' | 'new:persona' | `edit:${string}`

/** The draft's key of the editor's page. */
export const draftKey = (page: Exclude<PromptsPage, { page: 'list' }>): PromptDraftKey =>
  page.page === 'edit' ? `edit:${page.name}` : page.persona ? 'new:persona' : 'new:prompt'

type Drafts = Partial<Record<PromptDraftKey, PromptDraft>>

const noDrafts: Readonly<Drafts> = {}
const initialState: { byKey: Drafts } = { byKey: {} }

const promptDraftsSlice = createSlice({
  name: 'promptDrafts',
  initialState,
  reducers: {
    draftKept(state, action: PayloadAction<{ key: PromptDraftKey; draft: PromptDraft }>) {
      state.byKey[action.payload.key] = action.payload.draft
    },
    draftDropped(state, action: PayloadAction<PromptDraftKey>) {
      delete state.byKey[action.payload]
    }
  }
})

declare module '@app/store/store' {
  interface LazySlices extends WithSlice<typeof promptDraftsSlice> {}
}

export const { draftKept, draftDropped } = promptDraftsSlice.actions

export const selectPromptDrafts = (state: RootState): Readonly<Drafts> =>
  state.promptDrafts?.byKey ?? noDrafts

export function registerPromptDrafts(): void {
  promptDraftsSlice.injectInto(rootReducer)
}

/** The characters core counts: of the trimmed text, by code point. */
export function textLength(body: string): number {
  return [...body.replaceAll('\r\n', '\n').trim()].length
}

export const maxPromptText = 20_000
export const maxPersonaText = 4_000
