import { describe, expect, it } from 'vitest'
import { compactReason, compactState, type CompactState } from '@app/features/chat/compactState'
import type { RunSnapshot } from '@app/core/generated'
import type { RunView, TranscriptEntry } from '@app/features/runs'

const run = (overrides: Partial<RunSnapshot> = {}): RunSnapshot => ({
  id: 'run1',
  chatId: 'c1',
  model: 'm',
  profile: 'p',
  seq: 1,
  state: 'running',
  ...overrides
})

const inputs = (count: number): TranscriptEntry[] =>
  Array.from({ length: count }, (_, i) => ({
    kind: 'input' as const,
    key: `seq:${i + 1}`,
    runId: 'run1',
    seq: i + 1,
    time: 0,
    text: `q${i + 1}`,
    quotes: [],
    queued: false
  }))

const view = (activeRun: RunSnapshot | null, count = 4): RunView => ({
  seq: 1,
  entries: inputs(count),
  activeRun
})

describe('compactState', () => {
  it.each([
    ['a compact run running', view(run({ action: 'compact' })), 'running'],
    ['a compact run queued', view(run({ action: 'compact', state: 'queued' })), 'running'],
    ['an interrupted answer', view(run({ state: 'interrupted' })), 'interrupted'],
    ['an answer running', view(run()), 'answering'],
    ['four turns and no run', view(null), 'ready'],
    ['three turns and no run', view(null, 3), 'empty']
  ] as [string, RunView, CompactState][])('%s is %s', (_name, input, expected) => {
    expect(compactState(input)).toBe(expected)
  })
})

describe('compactReason', () => {
  it.each([
    ['ready', null],
    ['running', 'Summarising…'],
    ['answering', 'Stop the answer first'],
    ['interrupted', 'Continue the cut-off answer first'],
    ['empty', 'Nothing to summarise yet']
  ] as [CompactState, string | null][])('%s reads %s', (state, reason) => {
    expect(compactReason(state)).toBe(reason)
  })
})
