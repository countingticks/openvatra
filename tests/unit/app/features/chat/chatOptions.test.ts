import { describe, expect, it } from 'vitest'
import {
  defaultChatOptions,
  effortFor,
  fromLastOptions,
  parseChatOptions,
  sameOptions
} from '@app/features/chat/chatOptions'

const valid = { thinking: false, effort: 'high', preset: 'creative', instructions: 'Be brief' }

describe('parseChatOptions', () => {
  it('reads valid options and keeps only the four keys', () => {
    expect(parseChatOptions(JSON.stringify({ ...valid, extra: 1 }))).toEqual(valid)
  })

  it.each([true, false])('keeps search: %s', (search) => {
    expect(parseChatOptions(JSON.stringify({ ...valid, search }))).toEqual({ ...valid, search })
  })

  it('rejects search: "yes"', () => {
    expect(parseChatOptions(JSON.stringify({ ...valid, search: 'yes' }))).toBeNull()
  })

  it.each([
    ['nothing stored', null],
    ['text that is not JSON', 'nope'],
    ['JSON that is not an object', '"nope"'],
    ['a bad effort', JSON.stringify({ ...valid, effort: 'extreme' })],
    ['a missing key', JSON.stringify({ thinking: true, effort: 'low', preset: 'default' })]
  ])('returns null for %s', (_name, raw) => {
    expect(parseChatOptions(raw)).toBeNull()
  })
})

describe('fromLastOptions', () => {
  it('is the defaults with web search on when nothing was used last', () => {
    expect(fromLastOptions(null)).toEqual({ ...defaultChatOptions, search: true })
  })

  it('keeps the last choices without instructions', () => {
    expect(fromLastOptions({ thinking: false, effort: 'low', preset: 'creative' })).toEqual({
      thinking: false,
      effort: 'low',
      preset: 'creative',
      instructions: ''
    })
  })
})

describe('fromLastOptions search', () => {
  const last = { thinking: true, effort: 'low', preset: 'default' } as const

  it('carries search: true', () => {
    expect(fromLastOptions({ ...last, search: true }).search).toBe(true)
  })

  it.each([{ search: false }, {}])('leaves search out for %j', (extra) => {
    expect(fromLastOptions({ ...last, ...extra })).not.toHaveProperty('search')
  })
})

describe('sameOptions', () => {
  it('treats a missing search and false as the same, and true as different', () => {
    expect(sameOptions(valid as never, { ...valid, search: false } as never)).toBe(true)
    expect(sameOptions(valid as never, { ...valid, search: true } as never)).toBe(false)
  })
})

describe('effortFor', () => {
  it.each([
    ['a level the model takes', ['low', 'medium', 'high'], 'high', 'high'],
    ['the nearest, up on a tie', ['low', 'medium', 'xhigh'], 'high', 'xhigh'],
    ['the top level for a higher ask', ['low', 'medium', 'high'], 'max', 'high'],
    ['the bottom level for a lower ask', ['high', 'max'], 'low', 'high'],
    ['none for a model without efforts', [], 'medium', null]
  ] as const)('gives %s', (_name, efforts, want, expected) => {
    expect(effortFor(efforts, want)).toBe(expected)
  })
})
