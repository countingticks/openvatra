import { describe, expect, it } from 'vitest'
import type { TranscriptEntry } from '@app/features/runs/runView'
import { batchStart, revealStart } from '@app/features/runs/transcriptWindow'

// Eight turns of a 10-character input and a 3,000-character answer: a batch holds three turns.
const entries: TranscriptEntry[] = Array.from({ length: 8 }, (_, turn) => {
  const runId = `r${turn}`
  return [
    {
      kind: 'input',
      key: `i${turn}`,
      runId,
      seq: turn * 2,
      time: 0,
      text: 'Question 1',
      quotes: [],
      queued: false
    },
    {
      kind: 'answer',
      key: `a${turn}`,
      runId,
      seq: turn * 2 + 1,
      time: 0,
      parts: [{ kind: 'text', text: 'x'.repeat(3000) }],
      stats: null,
      partial: false,
      failed: false
    }
  ] as TranscriptEntry[]
}).flat()

describe('revealStart', () => {
  const start = batchStart(entries, entries.length)

  it('leaves the start when the entry is inside the window', () => {
    expect(revealStart(entries, start, start)).toBe(start)
    expect(revealStart(entries, start, entries.length - 1)).toBe(start)
  })

  it('starts the batch just before the window for an entry in it', () => {
    expect(revealStart(entries, start, start - 1)).toBe(batchStart(entries, start))
  })

  it('walks back twice for an entry two batches back', () => {
    const once = batchStart(entries, start)
    expect(once).toBeGreaterThan(0)
    expect(revealStart(entries, start, once - 1)).toBe(batchStart(entries, once))
    expect(revealStart(entries, start, 0)).toBe(0)
  })

  it('reveals the first entry from 0', () => {
    expect(revealStart(entries, start, 0)).toBe(0)
  })
})
