import { describe, expect, it } from 'vitest'
import type { Quote } from '@app/core/generated'
import type { TranscriptEntry } from '@app/features/runs/runView'
import { markGap, messageMarks } from '@app/features/runs/messageMarks'

const input = (seq: number, text: string, quotes: Quote[] = [], runId = 'r1'): TranscriptEntry => ({
  kind: 'input',
  key: `seq:${seq}`,
  runId,
  seq,
  time: 0,
  text,
  quotes,
  queued: false
})

const answer = (seq: number): TranscriptEntry => ({
  kind: 'answer',
  key: `seq:${seq}`,
  runId: 'r1',
  seq,
  time: 0,
  parts: [],
  stats: null,
  partial: false,
  failed: false
})

describe('messageMarks', () => {
  it('marks every input in order, queued ones too, and nothing else', () => {
    const entries: TranscriptEntry[] = [
      input(1, 'A'),
      answer(2),
      input(3, 'B'),
      { kind: 'summary', key: 'seq:4', runId: 'r1', seq: 4 },
      { kind: 'live', key: 'live:r1', runId: 'r1' },
      { kind: 'notice', key: 'n', runId: 'r1', notice: 'interrupted' }
    ]

    expect(messageMarks(entries)).toEqual([
      { key: 'seq:1', index: 0, label: 'A' },
      { key: 'seq:3', index: 2, label: 'B' }
    ])
  })

  it('labels with the first non-empty line of the text', () => {
    expect(messageMarks([input(1, '\n  \n  Hello there \nsecond')])[0].label).toBe('Hello there')
  })

  it('uses the first quote reply, then the quoted text, for a quote-only input', () => {
    expect(messageMarks([input(1, '  ', [{ text: 'quoted', reply: 'my reply' }])])[0].label).toBe('my reply')
    expect(messageMarks([input(1, '', [{ text: 'quoted' }])])[0].label).toBe('quoted')
    expect(messageMarks([input(1, '')])[0].label).toBe('')
  })

  it('cuts a long line to 60 characters and an ellipsis', () => {
    expect(messageMarks([input(1, 'a'.repeat(75))])[0].label).toBe(`${'a'.repeat(60)}…`)
  })
})

describe('markGap', () => {
  it.each([
    [40, 800, 8],
    [60, 800, 4],
    [100, 800, 3],
    [41, 2000, 8]
  ])('%i marks at %i px leave %i px', (count, height, gap) => {
    expect(markGap(count, height)).toBe(gap)
  })
})
