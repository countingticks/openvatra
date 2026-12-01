import { compactable, type RunView } from '@app/features/runs'

/** Why Compact now can or cannot run: ready, running behind something, or what is in the way. */
export type CompactState = 'ready' | 'answering' | 'interrupted' | 'pending' | 'empty'

/** The order is decision 102: a pending request first, then too little to summarise, then what is running. */
export function compactState(view: RunView): CompactState {
  const run = view.activeRun
  const active = run?.state === 'queued' || run?.state === 'running'
  if (active && view.entries.some((entry) => entry.kind === 'summarising' && entry.runId === run.id))
    return 'pending'
  if (!compactable(view)) return 'empty'
  if (run?.state === 'interrupted') return 'interrupted'
  return active ? 'answering' : 'ready'
}

const reasons = { pending: 'Summarising…', empty: 'Nothing to summarise yet' } as const

/** What stops Compact now from running: 'Summarising…', 'Nothing to summarise yet', or null when it can. */
export function compactReason(state: CompactState): string | null {
  return state === 'pending' || state === 'empty' ? reasons[state] : null
}

const descriptions: Record<Exclude<CompactState, 'pending' | 'empty'>, string> = {
  ready: 'Summarise earlier messages to free context',
  answering: 'Summarise after this answer',
  interrupted: 'End the cut-off answer and summarise'
}

/** The slash row's description when it can run. */
export function compactDescription(state: CompactState): string {
  return state === 'pending' || state === 'empty' ? reasons[state] : descriptions[state]
}
