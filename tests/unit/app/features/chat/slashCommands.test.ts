import { describe, expect, it } from 'vitest'
import { matchCommands, slashQuery, type SlashCommand } from '@app/features/chat/slashCommands'

const command = (name: string): SlashCommand => ({ name, description: '', disabled: null, run: () => {} })

describe('slashQuery', () => {
  it.each([
    ['/', ''],
    ['/Com', 'com'],
    ['hi /c', null],
    ['/compact now', null],
    ['//', null],
    ['', null]
  ])('%j is %j', (text, expected) => {
    expect(slashQuery(text)).toBe(expected)
  })
})

describe('matchCommands', () => {
  const commands = [command('compact'), command('clear'), command('help')]

  it('keeps the commands starting with the query, in order', () => {
    expect(matchCommands(commands, 'c').map((c) => c.name)).toEqual(['compact', 'clear'])
    expect(matchCommands(commands, '').map((c) => c.name)).toEqual(['compact', 'clear', 'help'])
  })

  it('finds none for a query nothing starts with', () => {
    expect(matchCommands(commands, 'x')).toEqual([])
  })
})
