import { describe, expect, it } from 'vitest'
import {
  compactDescription,
  compactReason,
  compactState,
  type CompactState
} from '@app/features/chat/compactState'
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
    attachments: [],
    queued: false
  }))

const view = (activeRun: RunSnapshot | null, count = 4, extra: TranscriptEntry[] = []): RunView => ({
  seq: 1,
  entries: [...inputs(count), ...extra],
  activeRun
})

const summarising: TranscriptEntry = { kind: 'summarising', key: 'seq:9', runId: 'run1' }

describe('compactState', () => {
  it.each([
    ['an answer running with a pending request', view(run(), 4, [summarising]), 'pending'],
    ['an answer queued with a pending request', view(run({ state: 'queued' }), 4, [summarising]), 'pending'],
    ['a compact run running', view(run({ action: 'compact' }), 4, [summarising]), 'pending'],
    ['a pending request of another run', view(run({ id: 'run2' }), 4, [summarising]), 'answering'],
    ['an interrupted answer', view(run({ state: 'interrupted' })), 'interrupted'],
    ['an interrupted run on three turns', view(run({ state: 'interrupted' }), 3), 'empty'],
    ['an answer running', view(run()), 'answering'],
    ['an answer running on three turns', view(run(), 3), 'empty'],
    ['four turns and no run', view(null), 'ready'],
    ['three turns and no run', view(null, 3), 'empty']
  ] as [string, RunView, CompactState][])('%s is %s', (_name, input, expected) => {
    expect(compactState(input)).toBe(expected)
  })
})

describe('compactReason and compactDescription', () => {
  it.each([
    ['ready', null, 'Summarise earlier messages to free context'],
    ['answering', null, 'Summarise after this answer'],
    ['interrupted', null, 'End the cut-off answer and summarise'],
    ['pending', 'Summarising…', 'Summarising…'],
    ['empty', 'Nothing to summarise yet', 'Nothing to summarise yet']
  ] as [CompactState, string | null, string][])('%s', (state, reason, description) => {
    expect(compactReason(state)).toBe(reason)
    expect(compactDescription(state)).toBe(description)
  })
})
