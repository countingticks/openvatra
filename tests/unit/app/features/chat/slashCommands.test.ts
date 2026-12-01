import { describe, expect, it } from 'vitest'
import { matchCommands, slashQuery, type SlashCommand } from '@app/features/chat/slashCommands'

const command = (name: string): SlashCommand => ({ name, description: '', disabled: null, run: () => {} })

describe('slashQuery', () => {
  it.each([
    ['/', { name: '', args: null }],
    ['/Com', { name: 'com', args: null }],
    ['/compact dates', { name: 'compact', args: 'dates' }],
    ['/compact ', { name: 'compact', args: '' }],
    ['/compact a\nb', null],
    ['hi /c', null],
    ['//', null],
    ['', null]
  ])('%j is %j', (text, expected) => {
    expect(slashQuery(text)).toEqual(expected)
  })
})

describe('matchCommands', () => {
  const commands = [command('compact'), command('clear'), command('help')]

  it('keeps the commands starting with the query, in order', () => {
    expect(matchCommands(commands, { name: 'c', args: null }).map((c) => c.name)).toEqual([
      'compact',
      'clear'
    ])
    expect(matchCommands(commands, { name: '', args: null }).map((c) => c.name)).toEqual([
      'compact',
      'clear',
      'help'
    ])
  })

  it('finds none for a query nothing starts with', () => {
    expect(matchCommands(commands, { name: 'x', args: null })).toEqual([])
  })

  it('keeps only the exact name once arguments follow, and none for a prefix', () => {
    expect(matchCommands(commands, { name: 'compact', args: 'dates' }).map((c) => c.name)).toEqual([
      'compact'
    ])
    expect(matchCommands(commands, { name: 'comp', args: 'x' })).toEqual([])
  })
})
