import { describe, expect, it } from 'vitest'
import type { ChatItem } from '@app/core/generated'
import { groupChats, nextLocalMidnight, type ChatNode } from '@app/features/chat/chatGroups'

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
      [chat('a', at(2026, 10, 18, 9)), chat('b', 2), chat('c', at(2026, 10, 18, 8)), chat('d', 1)],
      now
    )
    expect(groups.map((g) => [g.id, g.label, g.families.map((f) => f.chat.id)])).toEqual([
      ['today', 'Today', ['a', 'c']],
      ['older', 'Older', ['b', 'd']]
    ])
  })
})

describe('groupChats trees', () => {
  const today = at(2026, 10, 18, 9)
  type Shape = [string, Shape[]]
  const shapeOf = (node: ChatNode): Shape => [node.chat.id, node.branches.map(shapeOf)]
  const trees = (chats: ChatItem[]): [string, Shape][] =>
    groupChats(chats, now).flatMap((g) => g.families.map((f): [string, Shape] => [g.id, shapeOf(f)]))

  it('puts a branch under its source', () => {
    expect(trees([chat('b', today, 'a'), chat('a', today - 1)])).toEqual([['today', ['a', [['b', []]]]]])
  })

  it('makes a branch of a branch a child of its own source, not of the root', () => {
    expect(trees([chat('c', today, 'b'), chat('b', today - 1, 'a'), chat('a', today - 2)])).toEqual([
      ['today', ['a', [['b', [['c', []]]]]]]
    ])
  })

  it('keeps every level of a chain five deep', () => {
    const chain = [chat('e', 5, 'd'), chat('d', 4, 'c'), chat('c', 3, 'b'), chat('b', 2, 'a'), chat('a', 1)]
    expect(trees(chain)).toEqual([['older', ['a', [['b', [['c', [['d', [['e', []]]]]]]]]]]])
  })

  it('orders siblings and trees by their subtree newest time, ties in the input order', () => {
    const chats = [
      chat('s', today - 5),
      chat('x', today - 4, 's'),
      chat('y', today - 3, 's'),
      chat('deep', today, 'x'),
      chat('t', today - 1),
      chat('u', today - 1)
    ]
    expect(trees(chats)).toEqual([
      [
        'today',
        [
          's',
          [
            ['x', [['deep', []]]],
            ['y', []]
          ]
        ]
      ],
      ['today', ['t', []]],
      ['today', ['u', []]]
    ])
  })

  it('files a tree by its newest member', () => {
    expect(trees([chat('b', today, 'a'), chat('a', 0)])).toEqual([['today', ['a', [['b', []]]]]])
  })

  it('makes a branch whose source is not in the list a root', () => {
    expect(trees([chat('b', today, 'gone')])).toEqual([['today', ['b', []]]])
  })

  it('shows two chats naming each other as source once each', () => {
    expect(trees([chat('a', today, 'b'), chat('b', today - 1, 'a')])).toEqual([
      ['today', ['a', []]],
      ['today', ['b', []]]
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
