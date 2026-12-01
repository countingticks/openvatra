import { describe, expect, it } from 'vitest'
import type { ChatItem } from '@app/core/generated'
import { groupChats, nextLocalMidnight } from '@app/features/chat/chatGroups'

const at = (y: number, m: number, d: number, h = 0, min = 0, s = 0): number =>
  new Date(y, m, d, h, min, s).getTime()

const chat = (id: string, updatedAt: number, branchedFrom?: string): ChatItem => ({
  id,
  title: id,
  titleSource: 'auto',
  model: 'tiny',
  updatedAt,
  activeRun: null,
  ...(branchedFrom === undefined ? {} : { branchedFrom: { chatId: branchedFrom, title: branchedFrom } })
})

const now = at(2026, 10, 18, 15, 30)

const idsOf = (updatedAt: number): string | undefined => groupChats([chat('c', updatedAt)], now)[0]?.id

describe('groupChats', () => {
  it.each([
    ['00:00 today', at(2026, 10, 18), 'today'],
    ['23:59 yesterday', at(2026, 10, 17, 23, 59), 'week'],
    ['00:00 seven days ago', at(2026, 10, 11), 'week'],
    ['a minute before that', at(2026, 10, 10, 23, 59), 'older'],
    ['after now', now + 3_600_000, 'today']
  ])('puts a chat from %s in %s', (_name, updatedAt, group) => {
    expect(idsOf(updatedAt)).toBe(group)
  })

  it('leaves out empty groups and keeps the input order inside a group', () => {
    const groups = groupChats(
      [chat('a', at(2026, 10, 18, 9)), chat('b', 0), chat('c', at(2026, 10, 18, 8)), chat('d', 1)],
      now
    )
    expect(groups.map((g) => [g.id, g.label, g.families.map((f) => f.chat.id)])).toEqual([
      ['today', 'Today', ['a', 'c']],
      ['older', 'Older', ['b', 'd']]
    ])
  })
})

describe('groupChats families', () => {
  const today = at(2026, 10, 18, 9)
  const shape = (chats: ChatItem[]): [string, string, string[]][] =>
    groupChats(chats, now).flatMap((g) =>
      g.families.map((f): [string, string, string[]] => [g.id, f.chat.id, f.branches.map((b) => b.id)])
    )

  it('puts a branch in its source family, not on its own', () => {
    expect(shape([chat('b', today, 'a'), chat('a', today - 1)])).toEqual([['today', 'a', ['b']]])
  })

  it('puts a branch of a branch in the top source family, newest first', () => {
    expect(shape([chat('c', today, 'b'), chat('b', today - 1, 'a'), chat('a', today - 2)])).toEqual([
      ['today', 'a', ['c', 'b']]
    ])
  })

  it('files a family by its newest member', () => {
    expect(shape([chat('b', today, 'a'), chat('a', 0)])).toEqual([['today', 'a', ['b']]])
  })

  it('makes a branch whose source is not in the list its own family', () => {
    expect(shape([chat('b', today, 'gone')])).toEqual([['today', 'b', []]])
  })

  it('shows two chats naming each other as source once each', () => {
    expect(shape([chat('a', today, 'b'), chat('b', today - 1, 'a')])).toEqual([
      ['today', 'a', []],
      ['today', 'b', []]
    ])
  })
})

describe('nextLocalMidnight', () => {
  it('is a second later at 23:59:59', () => {
    const t = at(2026, 10, 18, 23, 59, 59)
    expect(nextLocalMidnight(t)).toBe(t + 1000)
  })

  it('is a day later at 00:00:00', () => {
    expect(nextLocalMidnight(at(2026, 10, 18))).toBe(at(2026, 10, 19))
  })
})
