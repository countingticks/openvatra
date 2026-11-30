import { describe, expect, it } from 'vitest'
import {
  defaultChatOptions,
  effortFor,
  fromLastOptions,
  parseChatOptions
} from '@app/features/chat/chatOptions'

const valid = { thinking: false, effort: 'high', preset: 'creative', instructions: 'Be brief' }

describe('parseChatOptions', () => {
  it('reads valid options and keeps only the four keys', () => {
    expect(parseChatOptions(JSON.stringify({ ...valid, extra: 1 }))).toEqual(valid)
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
  it('is the defaults when nothing was used last', () => {
    expect(fromLastOptions(null)).toEqual(defaultChatOptions)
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
