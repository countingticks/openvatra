import { createElement } from 'react'
import { act, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { findMatches, openCollapsed, textRanges } from '@app/features/runs/findText'
import type { TranscriptEntry } from '@app/features/runs/runView'
import { Expandable } from '@app/ui/Expandable'

vi.mock('@app/ui/expandableMeasure', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@app/ui/expandableMeasure')>()),
  measureLines: vi.fn(() => 20)
}))

const input = (
  key: string,
  text: string,
  quotes: { text: string; reply?: string }[] = []
): TranscriptEntry => ({
  kind: 'input',
  key,
  runId: 'r1',
  seq: 1,
  time: 0,
  text,
  quotes: quotes as never,
  attachments: [],
  queued: false
})

const answer = (key: string, parts: { kind: 'text' | 'reasoning'; text: string }[]): TranscriptEntry => ({
  kind: 'answer',
  key,
  runId: 'r1',
  seq: 2,
  time: 0,
  parts: parts as never,
  search: null,
  stats: null,
  partial: false,
  failed: false
})

describe('findMatches', () => {
  it('counts "zebra" in two answers and an input in entry order', () => {
    const entries = [
      input('a', 'a zebra'),
      answer('b', [{ kind: 'text', text: 'zebra and zebra' }]),
      answer('c', [{ kind: 'text', text: 'none' }])
    ]

    expect(findMatches(entries, 'zebra')).toEqual([
      { key: 'a', index: 0 },
      { key: 'b', index: 0 },
      { key: 'b', index: 1 }
    ])
  })

  it('ignores case and does not overlap matches', () => {
    expect(findMatches([answer('a', [{ kind: 'text', text: 'aaaa' }])], 'aa')).toHaveLength(2)
    expect(findMatches([answer('a', [{ kind: 'text', text: 'Zebra' }])], 'zEBRA')).toHaveLength(1)
  })

  it('searches a quote and its reply before the input text', () => {
    const entries = [input('a', 'zebra three', [{ text: 'zebra one', reply: 'zebra two' }])]

    expect(findMatches(entries, 'zebra').map((match) => match.index)).toEqual([0, 1, 2])
    expect(findMatches(entries, 'one')).toHaveLength(1)
    expect(findMatches(entries, 'two')).toHaveLength(1)
  })

  it('does not search reasoning, summaries, notices or the live entry', () => {
    const entries: TranscriptEntry[] = [
      answer('a', [
        { kind: 'reasoning', text: 'zebra thinking' },
        { kind: 'text', text: 'plain' }
      ]),
      {
        kind: 'summary',
        key: 's',
        runId: 'r1',
        seq: 3,
        text: 'zebra',
        focus: null,
        tokensBefore: null,
        tokensAfter: null,
        firstKeptSeq: null
      },
      { kind: 'summarising', key: 'u', runId: 'r1' },
      { kind: 'live', key: 'l', runId: 'r1' },
      { kind: 'notice', key: 'n', runId: 'r1', notice: 'interrupted', compact: false }
    ]

    expect(findMatches(entries, 'zebra')).toEqual([])
  })

  it('finds nothing for a one-character or blank query', () => {
    const entries = [answer('a', [{ kind: 'text', text: 'zebra z' }])]

    expect(findMatches(entries, 'z')).toEqual([])
    expect(findMatches(entries, '   ')).toEqual([])
    expect(findMatches(entries, ' z ')).toEqual([])
  })
})

describe('textRanges', () => {
  it('gives one range across a word split over spans', () => {
    const root = document.createElement('div')
    root.innerHTML = '<p>a ze<span>br</span><b>a</b> b</p>'

    const ranges = textRanges(root, 'zebra')

    expect(ranges).toHaveLength(1)
    expect(ranges[0].toString()).toBe('zebra')
    expect(ranges[0].startContainer).not.toBe(ranges[0].endContainer)
  })

  it('gives no range for text inside .katex', () => {
    const root = document.createElement('div')
    root.innerHTML = '<p>x <span class="katex">zebra</span> y</p>'

    expect(textRanges(root, 'zebra')).toEqual([])
  })
})

describe('openCollapsed', () => {
  it('opens a collapsed code block that holds the node', () => {
    const { container } = render(
      createElement(
        Expandable,
        { collapseOver: 15, showLines: 12, fade: 'white' } as React.ComponentProps<typeof Expandable>,
        createElement('code', null, 'zebra')
      )
    )
    const root = container
    const [range] = textRanges(root, 'zebra')
    expect(screen.getByRole('button', { name: 'Expand' })).toHaveAttribute('aria-expanded', 'false')

    act(() => openCollapsed(range.startContainer, root))

    expect(screen.getByRole('button', { name: 'Collapse' })).toHaveAttribute('aria-expanded', 'true')
  })
})
