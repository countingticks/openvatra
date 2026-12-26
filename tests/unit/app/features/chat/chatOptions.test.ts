import { describe, expect, it } from 'vitest'
import type { Model } from '@app/core/generated'
import {
  answerSampling,
  defaultChatOptions,
  effortFor,
  forModel,
  newChatOptions,
  parseChatOptions,
  sameOptions,
  shownEffort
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

  it('keeps a persona', () => {
    const stored = { ...valid, persona: 'tutor' }
    expect(parseChatOptions(JSON.stringify(stored))).toEqual(stored)
  })

  it.each([
    ['a draft stored without the field', valid],
    ['an empty one', { ...valid, persona: '' }]
  ])('reads %s as no persona', (_name, stored) => {
    expect(parseChatOptions(JSON.stringify(stored))).toEqual(valid)
  })

  it.each([1, null, ['tutor']])('rejects persona: %j', (persona) => {
    expect(parseChatOptions(JSON.stringify({ ...valid, persona }))).toBeNull()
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

describe('newChatOptions', () => {
  it('is the defaults with web search on when nothing was used last', () => {
    expect(newChatOptions({ lastOptions: null }, 'm')).toEqual({ ...defaultChatOptions, search: true })
  })

  it('keeps the last choices without instructions', () => {
    expect(
      newChatOptions({ lastOptions: { thinking: false, effort: 'low', preset: 'creative' } }, 'm')
    ).toEqual({
      thinking: false,
      effort: 'medium',
      preset: 'default',
      instructions: ''
    })
  })

  it.each([
    ['a', 'high'],
    ['b', 'medium'],
    ['odd', 'medium'],
    [null, 'medium']
  ])('starts %s at its own effort, not the last chat’s: %s', (model, effort) => {
    const lastOptions = { thinking: true, effort: 'low', preset: 'default' } as const
    expect(newChatOptions({ lastOptions, efforts: { a: 'high', odd: 'extreme' } }, model).effort).toBe(effort)
  })
})

describe('newChatOptions search', () => {
  const last = { thinking: true, effort: 'low', preset: 'default' } as const

  it('carries search: true', () => {
    expect(newChatOptions({ lastOptions: { ...last, search: true } }, 'm').search).toBe(true)
  })

  it.each([{ search: false }, {}])('leaves search out for %j', (extra) => {
    expect(newChatOptions({ lastOptions: { ...last, ...extra } }, 'm')).not.toHaveProperty('search')
  })
})

describe('custom sampling', () => {
  const full = {
    temperature: 0.4,
    topP: 0.9,
    minP: 0.05,
    topK: 40,
    repeatPenalty: 1.1,
    maxTokens: 512,
    seed: 0
  }
  const custom = { ...valid, preset: 'custom' }
  const parse = (sampling: unknown): unknown => parseChatOptions(JSON.stringify({ ...custom, sampling }))

  it('round-trips every field', () => {
    expect(parse(full)).toEqual({ ...custom, sampling: full })
  })

  it.each([{ topK: 1.5 }, { temperature: 3 }, 'x'])('rejects %j', (sampling) => {
    expect(parse(sampling)).toBeNull()
  })

  it('drops an unknown key and leaves out an empty sampling', () => {
    expect(parse({ temperature: 1, extra: 2 })).toEqual({ ...custom, sampling: { temperature: 1 } })
    expect(parse({})).toEqual(custom)
  })

  it('compares samplings field by field', () => {
    const base = { ...custom, sampling: { ...full } } as never
    expect(sameOptions(base, { ...custom, sampling: { ...full } } as never)).toBe(true)
    expect(sameOptions(custom as never, { ...custom, sampling: {} } as never)).toBe(true)
    expect(sameOptions(base, { ...custom, sampling: { ...full, topK: 41 } } as never)).toBe(false)
  })

  it('comes from the model’s own style, not the last options', () => {
    const styles = { a: { preset: 'custom', sampling: { topK: 9 } }, b: { preset: 'precise' } } as const
    const lastOptions = { thinking: true, effort: 'low', preset: 'custom', sampling: { topK: 5 } } as const
    const on = (model: string): unknown => newChatOptions({ lastOptions, styles }, model)
    expect(on('a')).toEqual({ ...defaultChatOptions, preset: 'custom', sampling: { topK: 9 } })
    expect(on('b')).toEqual({ ...defaultChatOptions, preset: 'precise' })
    expect(on('m')).toEqual(defaultChatOptions)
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

describe('shownEffort', () => {
  const lmh = ['low', 'medium', 'high']
  it.each([
    ['no thinking info', undefined, defaultChatOptions, null],
    ['a toggle model', { mode: 'toggle', efforts: lmh }, defaultChatOptions, 'medium'],
    [
      'a toggle model with thinking off',
      { mode: 'toggle', efforts: lmh },
      { ...defaultChatOptions, thinking: false },
      null
    ],
    [
      'an always model with thinking off',
      { mode: 'always', efforts: lmh },
      { ...defaultChatOptions, thinking: false },
      'medium'
    ],
    ['a toggle model without efforts', { mode: 'toggle', efforts: [] }, defaultChatOptions, null],
    [
      'the nearest level',
      { mode: 'always', efforts: ['low', 'medium', 'xhigh'] },
      { ...defaultChatOptions, effort: 'high' },
      'xhigh'
    ]
  ] as const)('gives %s', (_name, thinking, options, expected) => {
    expect(shownEffort(thinking as never, options)).toBe(expected)
  })
})

describe('answerSampling', () => {
  type Known = Pick<Model, 'thinking' | 'sampling'>
  const sampling: Known['sampling'] = { thinking: { temperature: 0.6 }, noThinking: { temperature: 0.7 } }
  const withMode = (mode: 'none' | 'always' | 'toggle'): Known => ({
    thinking: { mode, efforts: [] },
    sampling
  })
  const on = { thinking: true }
  const off = { thinking: false }
  it.each<[string, Known, { thinking: boolean }, number]>([
    ['no thinking', withMode('none'), on, 0.7],
    ['a model without thinking info', { sampling }, on, 0.7],
    ['a toggle model with thinking on', withMode('toggle'), on, 0.6],
    ['a toggle model with thinking off', withMode('toggle'), off, 0.7],
    ['an always model with thinking off', withMode('always'), off, 0.6]
  ])('gives the right set for %s', (_name, model, options, expected) => {
    expect(answerSampling(model, options).temperature).toBe(expected)
  })

  it.each<[string, Known | undefined]>([
    ['a model without sampling', { thinking: { mode: 'toggle', efforts: [] } }],
    ['no model', undefined]
  ])('gives nothing for %s', (_name, model) => {
    expect(answerSampling(model, { thinking: true })).toEqual({})
  })
})

describe('persona', () => {
  const base = { ...defaultChatOptions }

  it.each([
    ['absent and absent', {}, {}, true],
    ['absent and empty', {}, { persona: '' }, true],
    ['the same name', { persona: 'tutor' }, { persona: 'tutor' }, true],
    ['another name', { persona: 'tutor' }, { persona: 'editor' }, false],
    ['a name and none', { persona: 'tutor' }, {}, false]
  ])('compares %s', (_name, a, b, same) => {
    expect(sameOptions({ ...base, ...a }, { ...base, ...b })).toBe(same)
  })

  it('is kept when the model changes', () => {
    expect(forModel({ ...base, persona: 'tutor' }, { efforts: { m: 'high' } }, 'm').persona).toBe('tutor')
  })

  it('is never there in a new chat', () => {
    const lastOptions = { thinking: true, effort: 'low', preset: 'default', persona: 'tutor' } as const
    expect(newChatOptions({ lastOptions }, 'm')).not.toHaveProperty('persona')
  })
})
