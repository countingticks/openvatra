import { compactable, type RunView } from '@app/features/runs'

/** Why Compact now can or cannot run: ready, or what is in the way. */
export type CompactState = 'ready' | 'answering' | 'interrupted' | 'empty' | 'running'

export function compactState(view: RunView): CompactState {
  const run = view.activeRun
  if (run?.action === 'compact' && (run.state === 'queued' || run.state === 'running')) return 'running'
  if (run?.state === 'interrupted') return 'interrupted'
  if (run !== null) return 'answering'
  return compactable(view) ? 'ready' : 'empty'
}

const reasons: Record<Exclude<CompactState, 'ready'>, string> = {
  running: 'Summarising…',
  answering: 'Stop the answer first',
  interrupted: 'Continue the cut-off answer first',
  empty: 'Nothing to summarise yet'
}

/** What stops Compact now from running, or null when it can. */
export function compactReason(state: CompactState): string | null {
  return state === 'ready' ? null : reasons[state]
}
