// Live text of every answering run, from core's ephemeral deltas; never patched into the durable transcript.
import { createSlice, type WithSlice } from '@reduxjs/toolkit'
import { coreEvent, liveDeltas } from '@app/core/events'
import type { SchedState } from '@app/core/generated'
import type { RootState } from '@app/store/store'
import { runIdOf, type LiveAnswer } from './runView'

export interface LiveState {
  runs: Record<string, LiveAnswer>
  sched: SchedState | null
}

const initialState: LiveState = { runs: {}, sched: null }

export const liveSlice = createSlice({
  name: 'live',
  initialState,
  reducers: {},
  extraReducers: (builder) => {
    builder.addCase(liveDeltas, (state, action) => {
      for (const event of action.payload) {
        const runId = runIdOf(event)
        if (runId === null) continue
        const entry = state.runs[runId] ?? { text: '', reasoning: '', n: 0, reasoningAt: null }
        // A delta the entry already holds (from a partial, or sent twice) would double its text (decision 11).
        if (event.data.n <= entry.n) continue
        if (event.type === 'message.delta') entry.text += event.data.text
        else {
          entry.reasoning += event.data.text
          entry.reasoningAt ??= Date.now()
        }
        entry.n = event.data.n
        state.runs[runId] = entry
      }
    })
    builder.addCase(coreEvent, (state, action) => {
      const event = action.payload
      const runId = runIdOf(event)
      switch (event.type) {
        case 'prompt.progress': {
          if (runId === null) return
          const entry = state.runs[runId] ?? { text: '', reasoning: '', n: 0, reasoningAt: null }
          const { processed, total } = event.data
          entry.progress = { processed, total, since: entry.progress?.since ?? Date.now() }
          state.runs[runId] = entry
          return
        }
        case 'search.progress': {
          if (runId === null) return
          const entry = state.runs[runId] ?? { text: '', reasoning: '', n: 0, reasoningAt: null }
          entry.search = { stage: event.data.stage, pages: event.data.pages ?? 0 }
          state.runs[runId] = entry
          return
        }
        case 'search.completed':
        case 'search.failed': {
          if (runId === null) return
          if (event.type === 'search.completed' && event.data.skipped) {
            // nothing was searched: drop the progress line and leave no outcome behind
            const skipped = state.runs[runId]
            if (skipped !== undefined) delete skipped.search
            return
          }
          const entry = state.runs[runId] ?? { text: '', reasoning: '', n: 0, reasoningAt: null }
          entry.searched =
            event.type === 'search.completed'
              ? { queries: event.data.queries, sources: event.data.sources }
              : { queries: event.data.queries ?? [], sources: [], failed: event.data.reason }
          delete entry.search
          state.runs[runId] = entry
          return
        }
        case 'message.partial': {
          if (runId === null) return
          const entry = state.runs[runId]
          if (entry !== undefined && event.data.n < entry.n) return
          const { text, reasoning, n } = event.data
          const reasoningAt = entry?.reasoningAt ?? (reasoning !== '' ? Date.now() : null)
          state.runs[runId] = {
            text,
            reasoning,
            n,
            reasoningAt,
            ...(entry?.search ? { search: entry.search } : {}),
            ...(entry?.searched ? { searched: entry.searched } : {})
          }
          return
        }
        case 'message.completed':
        case 'run.finished':
          // chat.deleted needs nothing: core finishes the chat's runs before it deletes the chat.
          if (runId !== null) delete state.runs[runId]
          return
        case 'sched.state':
          state.sched = event.data
          return
      }
    })
  }
})

declare module '@app/store/store' {
  interface LazySlices extends WithSlice<typeof liveSlice> {}
}

export const selectLiveAnswer = (state: RootState, runId: string): LiveAnswer | undefined =>
  state.live?.runs[runId]

export const selectSched = (state: RootState): SchedState | null => state.live?.sched ?? null
