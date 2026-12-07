// A chat's transcript as the window shows it, and how core's run events change it. Pure: no React, no Redux.
import type {
  Attachment,
  Event,
  MessagePart,
  MessageStats,
  Quote,
  RunError,
  RunSnapshot,
  SchedState,
  SearchProgress,
  Transcript,
  TranscriptItem,
  WebSearch
} from '@app/core/generated'

export type TranscriptEntry =
  | {
      kind: 'input'
      key: string
      runId: string
      seq: number
      time: number
      text: string
      quotes: Quote[]
      attachments: Attachment[]
      queued: boolean
    }
  | {
      kind: 'answer'
      key: string
      runId: string
      seq: number
      time: number
      parts: MessagePart[]
      search: WebSearch | null
      stats: MessageStats | null
      partial: boolean
      failed: boolean
    }
  | {
      kind: 'summary'
      key: string
      runId: string
      seq: number
      text: string
      focus: string | null
      tokensBefore: number | null
      tokensAfter: number | null
      firstKeptSeq: number | null
    }
  | { kind: 'summarising'; key: string; runId: string }
  | { kind: 'live'; key: string; runId: string }
  | { kind: 'notice'; key: string; runId: string; notice: 'interrupted'; compact: boolean }
  | { kind: 'notice'; key: string; runId: string; notice: 'failed'; error: RunError; compact: boolean }

export interface RunView {
  seq: number
  entries: TranscriptEntry[]
  activeRun: RunSnapshot | null
}

/** Live text of one answering run (liveSlice). `reasoningAt`: Date.now() at its first reasoning delta. */
export interface LiveAnswer {
  text: string
  reasoning: string
  n: number
  reasoningAt: number | null
  /** Prompt reading, from prompt.progress; `since` is Date.now() at the run's first one. */
  progress?: { processed: number; total: number; since: number }
  /** The search stage in progress, from search.progress. */
  search?: { stage: SearchProgress['stage']; pages: number }
  /** The search's outcome, from search.completed or search.failed. */
  searched?: WebSearch
}

export type AnswerState = 'idle' | 'thinking' | 'streaming'

export const emptyTranscript: Transcript = {
  seq: 0,
  items: [],
  runs: [],
  context: { used: 0, size: 0, parts: { system: 0, messages: 0, messageCount: 0, search: 0, files: 0 } }
}

const inputEntry = (item: TranscriptItem, queued: boolean): TranscriptEntry => ({
  kind: 'input',
  key: `seq:${item.seq}`,
  runId: item.runId,
  seq: item.seq,
  time: item.time,
  text: item.text ?? '',
  quotes: item.quotes ?? [],
  attachments: item.attachments ?? [],
  queued
})

const answerEntry = (item: TranscriptItem): TranscriptEntry => ({
  kind: 'answer',
  key: `seq:${item.seq}`,
  runId: item.runId,
  seq: item.seq,
  time: item.time,
  parts: item.parts ?? [],
  search: item.search ?? null,
  stats: item.stats ?? null,
  partial: item.partial ?? false,
  failed: item.failed ?? false
})

/** The index of the last item of `list` with a seq below `seq`; -1 when none. */
const lastBefore = (list: TranscriptItem[], seq: number): number => list.findLastIndex((x) => x.seq < seq)

/**
 * One run's entries: each input followed by its answer (the n-th answer is the n-th input's). A summary sits after
 * the run's last answer before it, a compact request after the entries of the run's last input before it
 * (decision 100); either goes at the run's top when there is none.
 */
function runEntries(
  runId: string,
  items: TranscriptItem[],
  active: RunSnapshot | null,
  run: RunSnapshot | undefined
): TranscriptEntry[] {
  const inputs = items.filter((item) => item.kind === 'input')
  const answers = items.filter((item) => item.kind === 'answer')
  const answering = active?.id === runId && (active.state === 'queued' || active.state === 'running')
  const interrupted = active?.id === runId && active.state === 'interrupted'
  const compact = (run ?? (active?.id === runId ? active : undefined))?.action === 'compact'

  // Markers by the group (an input with its answer) they follow; -1 is the run's top.
  const markers = new Map<number, { seq: number; entry: TranscriptEntry }[]>()
  const mark = (at: number, seq: number, entry: TranscriptEntry | null): void => {
    if (entry !== null) markers.set(at, [...(markers.get(at) ?? []), { seq, entry }])
  }
  let requesting = false
  for (const item of items) {
    if (item.kind === 'summary') {
      mark(lastBefore(answers, item.seq), item.seq, {
        kind: 'summary',
        key: `seq:${item.seq}`,
        runId,
        seq: item.seq,
        text: item.text ?? '',
        focus: item.focus ?? null,
        tokensBefore: item.tokensBefore ?? null,
        tokensAfter: item.tokensAfter ?? null,
        firstKeptSeq: item.firstKeptSeq ?? null
      })
    } else if (item.kind === 'compact') {
      let entry: TranscriptEntry | null = null
      if (item.compactState === 'pending') {
        requesting = true
        entry = { kind: 'summarising', key: `seq:${item.seq}`, runId }
      } else if (item.compactState === 'failed' && item.error) {
        entry = {
          kind: 'notice',
          key: `compact:${item.seq}`,
          runId,
          notice: 'failed',
          error: item.error,
          compact: true
        }
      }
      mark(lastBefore(inputs, item.seq), item.seq, entry)
    }
  }
  const after = (at: number): TranscriptEntry[] =>
    (markers.get(at) ?? []).sort((a, b) => a.seq - b.seq).map((marker) => marker.entry)

  const out: TranscriptEntry[] = after(-1)
  let waiting = false
  inputs.forEach((input, i) => {
    out.push(inputEntry(input, waiting))
    if (i < answers.length) {
      out.push(answerEntry(answers[i]))
    } else if ((answering || interrupted) && !waiting) {
      // The input being answered: the live answer goes under it, the inputs after it wait their turn.
      waiting = true
      if (answering) out.push({ kind: 'live', key: `live:${runId}`, runId })
    }
    out.push(...after(i))
  })
  answers.slice(inputs.length).forEach((answer, i) => {
    out.push(answerEntry(answer), ...after(inputs.length + i))
  })
  // Before its input arrives the run shows a live answer; once every input is answered the run is only
  // finishing (a title step), so nothing live follows the last answer.
  if (answering && inputs.length === 0 && !requesting) out.push({ kind: 'live', key: `live:${runId}`, runId })
  if (interrupted) out.push({ kind: 'notice', key: `notice:${runId}`, runId, notice: 'interrupted', compact })
  // A run that ended failed on its last compact request shows that request's notice only (decision 98).
  const last = items.reduce<TranscriptItem | null>(
    (best, item) => (best && best.seq > item.seq ? best : item),
    null
  )
  const endedOnRequest = last?.kind === 'compact' && last.compactState === 'failed'
  if (run?.state === 'failed' && run.error && !endedOnRequest) {
    out.push({ kind: 'notice', key: `notice:${runId}`, runId, notice: 'failed', error: run.error, compact })
  }
  return out
}

/** Orders a transcript as the engine reads it (its `conversation`), with the live answer and notices in place. */
export function runView(transcript: Transcript): RunView {
  const activeRun = transcript.activeRun ?? null
  const byRun = new Map<string, TranscriptItem[]>()
  for (const item of transcript.items) {
    const list = byRun.get(item.runId)
    if (list) list.push(item)
    else byRun.set(item.runId, [item])
  }
  const runs = new Map(transcript.runs.map((run) => [run.id, run]))
  const entries = [...byRun].flatMap(([runId, items]) => runEntries(runId, items, activeRun, runs.get(runId)))
  return { seq: transcript.seq, entries, activeRun }
}

type RunState = RunSnapshot['state']

/** Whether core counts an item as a message of the context: an input, or an answer with text that did not fail. */
function counted(item: TranscriptItem): boolean {
  if (item.kind === 'input') return true
  return (
    item.kind === 'answer' &&
    !item.failed &&
    (item.parts ?? []).some((part) => part.kind === 'text' && part.text !== '')
  )
}

/** The transcript's context with its message count changed by `delta` (never below 0) or set. */
function withMessageCount(context: Transcript['context'], count: number): Transcript['context'] {
  return { ...context, parts: { ...context.parts, messageCount: Math.max(0, count) } }
}

/** The transcript with one run's state (and error) changed, in its list and as the active run. */
function withRunState(
  transcript: Transcript,
  runId: string,
  state: RunState,
  error?: RunError | null
): Transcript {
  const change = (run: RunSnapshot): RunSnapshot =>
    error === undefined ? { ...run, state } : { ...run, state, error }
  const active = transcript.activeRun ?? null
  return {
    ...transcript,
    runs: transcript.runs.map((run) => (run.id === runId ? change(run) : run)),
    activeRun: active?.id === runId ? change(active) : active
  }
}

/** The transcript with the compact request at `requestSeq` settled; unchanged without one. */
function settleRequest(
  transcript: Transcript,
  requestSeq: number | undefined,
  state: 'done' | 'failed' | 'skipped',
  error?: RunError
): Transcript {
  if (requestSeq === undefined) return transcript
  return {
    ...transcript,
    items: transcript.items.map((item) =>
      item.kind === 'compact' && item.seq === requestSeq
        ? { ...item, compactState: state, ...(error ? { error } : {}) }
        : item
    )
  }
}

/** Applies one durable event past the transcript's seq; anything else returns the transcript itself. */
export function applyRunEvent(transcript: Transcript, event: Event): Transcript {
  if (event.seq === undefined || event.seq <= transcript.seq) return transcript
  const seq = event.seq
  const next: Transcript = { ...transcript, seq }
  const runId = runIdOf(event) ?? ''
  switch (event.type) {
    case 'run.queued': {
      const run: RunSnapshot = {
        id: runId,
        chatId: event.data.chatId,
        state: 'queued',
        profile: event.data.profile,
        model: event.data.model,
        seq,
        error: null,
        ...(event.data.action ? { action: event.data.action } : {})
      }
      return { ...next, runs: [...next.runs, run], activeRun: run }
    }
    case 'input.received': {
      const files = event.data.attachments ?? []
      const fileTokens = files.reduce((sum, file) => sum + file.tokens, 0)
      const counts = withMessageCount(next.context, next.context.parts.messageCount + 1)
      return {
        ...next,
        items: [
          ...next.items,
          {
            kind: 'input',
            seq,
            runId,
            time: event.time,
            text: event.data.text,
            ...(event.data.quotes?.length ? { quotes: event.data.quotes } : {}),
            ...(files.length ? { attachments: files } : {})
          }
        ],
        context: {
          ...counts,
          used:
            next.context.used + estimateTokens(quotedInput(event.data.text, event.data.quotes)) + fileTokens,
          parts: { ...counts.parts, files: counts.parts.files + fileTokens }
        }
      }
    }
    case 'run.started':
    case 'run.resumed':
      return withRunState(next, runId, 'running')
    case 'run.paused':
      return withRunState(next, runId, 'interrupted')
    case 'message.completed': {
      const { stats, partial } = event.data
      // Core's transcript carries the search beside the parts, not among them.
      const found = event.data.parts.find((part) => part.kind === 'search')
      const parts = event.data.parts.filter((part) => part !== found)
      const answer: TranscriptItem = {
        kind: 'answer',
        seq,
        runId,
        time: event.time,
        parts,
        stats,
        partial,
        ...(found?.search ? { search: found.search } : {})
      }
      return {
        ...next,
        items: [...next.items, answer],
        context: {
          ...withMessageCount(next.context, next.context.parts.messageCount + (counted(answer) ? 1 : 0)),
          used: stats.promptTokens + stats.answerTokens,
          size: stats.contextSize > 0 ? stats.contextSize : next.context.size
        }
      }
    }
    case 'compact.requested':
      return {
        ...next,
        items: [
          ...next.items,
          {
            kind: 'compact',
            seq,
            runId,
            time: event.time,
            compactState: 'pending',
            ...(event.data.focus ? { text: event.data.focus } : {})
          }
        ]
      }
    case 'compaction.failed':
      return settleRequest(next, event.data.requestSeq, 'failed', event.data.error)
    case 'compaction.skipped':
      return settleRequest(next, event.data.requestSeq, 'skipped')
    case 'compaction.completed': {
      const items: TranscriptItem[] = [
        ...settleRequest(next, event.data.requestSeq, 'done').items,
        {
          kind: 'summary',
          seq,
          runId,
          time: event.time,
          text: event.data.summary,
          ...(event.data.focus ? { focus: event.data.focus } : {}),
          tokensBefore: event.data.tokensBefore,
          tokensAfter: event.data.tokensAfter,
          firstKeptSeq: event.data.firstKeptSeq
        }
      ]
      const kept = items.filter((item) => item.seq >= event.data.firstKeptSeq && counted(item)).length
      return {
        ...next,
        items,
        context: { ...withMessageCount(next.context, kept), used: event.data.tokensAfter }
      }
    }
    case 'turn.retracted': {
      const retracted = event.data.runId
      const removed = next.items.filter((item) => item.runId === retracted && counted(item)).length
      return {
        ...next,
        items: next.items.filter((item) => item.runId !== retracted),
        context: withMessageCount(next.context, next.context.parts.messageCount - removed)
      }
    }
    case 'run.finished': {
      const finished = withRunState(next, runId, event.data.state, event.data.error ?? null)
      // A request still pending when its run ends will never run (decision 99).
      finished.items = finished.items.map((item) =>
        item.kind === 'compact' && item.runId === runId && item.compactState === 'pending'
          ? { ...item, compactState: 'skipped' }
          : item
      )
      if (finished.activeRun?.id === runId) finished.activeRun = null
      if (event.data.state !== 'failed') return finished
      // Only the answer the failure cut off is failed; a complete earlier answer of the run stays (decision 23).
      const last = finished.items.findLastIndex((item) => item.runId === runId && item.kind === 'answer')
      if (last < 0 || !finished.items[last].partial) return finished
      const items = [...finished.items]
      const wasCounted = counted(items[last])
      items[last] = { ...items[last], failed: true }
      return {
        ...finished,
        items,
        context: withMessageCount(
          finished.context,
          finished.context.parts.messageCount - (wasCounted ? 1 : 0)
        )
      }
    }
    default:
      return next
  }
}

/** The run an event belongs to: the id in its `run:<id>` stream. */
export function runIdOf(event: Event): string | null {
  return event.stream.startsWith('run:') ? event.stream.slice('run:'.length) : null
}

/** The chat an event belongs to, from its payload or its `chat:<id>` stream. */
export function chatIdOf(event: Event): string | null {
  switch (event.type) {
    case 'run.queued':
    case 'run.started':
    case 'run.paused':
    case 'run.resumed':
    case 'run.finished':
    case 'input.received':
    case 'message.completed':
    case 'compaction.completed':
    case 'compact.requested':
    case 'compaction.failed':
    case 'compaction.skipped':
    case 'chat.deleted':
      return event.data.chatId
    case 'chat.created':
    case 'chat.titled':
    case 'chat.model':
    case 'chat.options':
    case 'turn.retracted':
      return event.stream.startsWith('chat:') ? event.stream.slice('chat:'.length) : null
    default:
      return null
  }
}

/** Tokens a text costs, roughly, the way core's budget.EstimateTokens counts them. */
export function estimateTokens(text: string): number {
  return Math.ceil(Array.from(text).length / 3.5)
}

/** An input as core's prompt writes it: each quote as a "> " blockquote, its reply under it, a blank line apart, then the text when not blank. */
export function quotedInput(text: string, quotes: readonly Quote[] | undefined): string {
  const blocks = (quotes ?? [])
    .filter((quote) => quote.text !== '')
    .map((quote) => {
      const block = quote.text
        .split('\n')
        .map((line) => {
          const bare = line.endsWith('\r') ? line.slice(0, -1) : line
          return bare === '' ? '>' : `> ${bare}`
        })
        .join('\n')
      return quote.reply ? `${block}\n\n${quote.reply}` : block
    })
  if (blocks.length === 0) return text
  return text.trim() === '' ? blocks.join('\n\n') : `${blocks.join('\n\n')}\n\n${text}`
}

/** What Ember shows for the open chat: text streaming, thinking (queued, loading, reasoning) or idle. */
export function answerState(
  activeRun: RunSnapshot | null,
  live: LiveAnswer | undefined,
  hasLiveEntry = true
): AnswerState {
  if (activeRun === null || !hasLiveEntry || activeRun.state === 'interrupted') return 'idle'
  if (activeRun.state === 'running' && live !== undefined && live.text !== '') return 'streaming'
  return 'thinking'
}

/** Why an answer has not started yet, while nothing of it shows: waiting for the lease, or the model loading. */
export function waitingLine({
  activeRun,
  live,
  sched,
  model,
  modelLoading
}: {
  activeRun: RunSnapshot | null
  live: LiveAnswer | undefined
  sched: SchedState | null
  model: string
  modelLoading: boolean
}): string | null {
  if (activeRun === null || (activeRun.state !== 'queued' && activeRun.state !== 'running')) return null
  if (live !== undefined && (live.text !== '' || live.reasoning !== '')) return null
  const waiting = sched?.waiting.find((entry) => entry.runId === activeRun.id)
  if (waiting) return `Waiting: ${waiting.why}`
  if (modelLoading) return `Loading ${model}…`
  return null
}

/** The keys of the input entries that are the first input of their run. */
export function firstInputs(entries: TranscriptEntry[]): Set<string> {
  const runs = new Set<string>()
  const keys = new Set<string>()
  for (const entry of entries) {
    if (entry.kind !== 'input' || runs.has(entry.runId)) continue
    runs.add(entry.runId)
    keys.add(entry.key)
  }
  return keys
}

/** How many input and answer entries come after the entry with this key; 0 when the key is not there. */
export function messagesAfter(entries: TranscriptEntry[], key: string): number {
  const at = entries.findIndex((entry) => entry.key === key)
  if (at < 0) return 0
  return entries.slice(at + 1).filter((entry) => entry.kind === 'input' || entry.kind === 'answer').length
}

/** Whether Compact now would summarise anything: core's `budget.NowCut` rule over the entries. */
export function compactable(view: RunView): boolean {
  const summaries = view.entries.filter((entry) => entry.kind === 'summary')
  const last = summaries.reduce<(typeof summaries)[number] | null>(
    (best, entry) => (best === null || entry.seq > best.seq ? entry : best),
    null
  )
  const from = last === null ? 0 : (last.firstKeptSeq ?? last.seq)
  return view.entries.filter((entry) => entry.kind === 'input' && entry.seq >= from).length >= 4
}

/** The seq of the newest answer that did not fail (a stopped one counts): where Branch continues from; null if none. */
export function lastAnswerSeq(view: RunView): number | null {
  let best: number | null = null
  for (const entry of view.entries) {
    if (entry.kind === 'answer' && !entry.failed && (best === null || entry.seq > best)) best = entry.seq
  }
  return best
}
