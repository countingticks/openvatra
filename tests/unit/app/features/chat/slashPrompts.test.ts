import { describe, expect, it } from 'vitest'
import type { PromptItem } from '@app/core/generated'
import { fillPrompt, matchPrompts, promptQuery } from '@app/features/chat/slashPrompts'

const prompt = (name: string): PromptItem => ({
  name,
  body: 'x',
  description: '',
  persona: false,
  updatedAt: 0
})

describe('promptQuery', () => {
  it.each([
    ['/', { name: '', args: null }],
    ['/rezumă', { name: 'rezumă', args: null }],
    // The same word, typed as `a` with a combining breve.
    ['/rezuma\u0306', { name: 'rezumă', args: null }],
    ['/Summary', { name: 'summary', args: null }],
    ['/explain-c', { name: 'explain-c', args: null }],
    ['/summary ', { name: 'summary', args: '' }],
    ['/summary\ntwo\nlines', { name: 'summary', args: 'two\nlines' }],
    ['/usr', { name: 'usr', args: null }],
    ['/usr/bin is a path', null],
    ['//', null],
    ['hi /c', null],
    ['summary', null],
    ['', null]
  ])('reads %j', (text, query) => {
    expect(promptQuery(text)).toEqual(query)
  })
})

describe('matchPrompts', () => {
  const prompts = ['weekly-sum', 'summary', 'sum', 'tutor'].map(prompt)

  it.each([
    ['', null, ['weekly-sum', 'summary', 'sum', 'tutor']],
    ['sum', null, ['summary', 'sum', 'weekly-sum']],
    ['tu', null, ['tutor']],
    ['zz', null, []],
    ['sum', '', ['sum']],
    ['sum', 'more text', ['sum']],
    ['su', 'more text', []],
    ['', 'more text', []]
  ])('finds %j with the text %j', (name, args, names) => {
    expect(matchPrompts(prompts, { name, args }).map((found) => found.name)).toEqual(names)
  })
})

describe('fillPrompt', () => {
  it.each([
    ['two placeholders', 'A {{text}} B {{text}} C', ' x ', 'A x B x C', 3],
    ['two placeholders, nothing typed', 'A {{text}} B {{text}}', '', 'A  B ', 2],
    ['no placeholder', 'Summarise.', ' the notes ', 'Summarise.\n\nthe notes', 21],
    ['no placeholder, nothing typed', 'Summarise.', '  ', 'Summarise.', 10],
    ['one at the start', '{{text}}, please', 'Stop', 'Stop, please', 4],
    ['one at the end', 'Summarise {{text}}', 'this', 'Summarise this', 14],
    ['typed text that means something to replace', '<{{text}}>', '$& {{text}}', '<$& {{text}}>', 12]
  ])('fills a text with %s', (_, body, typed, text, caret) => {
    expect(fillPrompt(body, typed)).toEqual({ text, caret })
  })
})
