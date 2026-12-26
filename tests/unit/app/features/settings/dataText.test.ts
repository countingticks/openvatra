import { describe, expect, it } from 'vitest'
import type { ImportResult } from '@app/core/generated'
import {
  cancelledImportText,
  importedText,
  percentOf,
  restoredText,
  sizeProgress,
  stagedText,
  undoText
} from '@app/features/settings/dataText'

const gb = 1024 ** 3
const result = (imported: number, existing = 0, unreadable = 0): ImportResult => ({
  imported,
  existing,
  unreadable,
  empty: 0
})

describe('dataText', () => {
  it.each([
    [result(812), '812 chats imported.'],
    [result(812, 14, 3), "812 chats imported. 14 were here already. 3 couldn't be read."],
    [result(1, 1), '1 chat imported. 1 was here already.'],
    [result(12_000, 1_400, 1_003), "12,000 chats imported. 1,400 were here already. 1,003 couldn't be read."],
    [result(0, 812), 'No new chats: 812 were here already.'],
    [result(0), 'No chats found in this file.'],
    [result(0, 0, 3), "No chats found in this file. 3 couldn't be read."]
  ])('says what an import did: %o', (done, text) => {
    expect(importedText(done)).toBe(text)
  })

  it.each([
    [result(214), 'Cancelled. 214 chats were imported before that.'],
    [result(1), 'Cancelled. 1 chat was imported before that.'],
    [result(0), 'Cancelled.'],
    [undefined, 'Cancelled.']
  ])('says what a cancelled import left: %o', (done, text) => {
    expect(cancelledImportText(done)).toBe(text)
  })

  it('says how far a job is', () => {
    expect(sizeProgress('Backing up', 1.2 * gb, 3.4 * gb)).toBe('Backing up… 1.2 of 3.4 GB')
    expect(sizeProgress('Backing up', 1000 * gb, 1234.5 * gb)).toBe('Backing up… 1,000.0 of 1,234.5 GB')
    expect(sizeProgress('Backing up', 4.2 * 1024 ** 2, 20 * 1024 ** 2)).toBe('Backing up… 4.2 of 20.0 MB')
    expect(sizeProgress('Backing up', 0, 0)).toBe('Backing up…')
    expect([percentOf(40, 100), percentOf(0, 0), percentOf(5, 3)]).toEqual([40, 0, 100])
  })

  it('writes the dates and counts of the rows and dialogs', () => {
    const at = (year: number, month: number, date: number): number =>
      new Date(year, month, date, 12).getTime()

    expect(restoredText({ restoredAt: at(2026, 11, 26), until: at(2027, 0, 2) })).toBe(
      'Restored. What was here before is kept until 2 January.'
    )
    expect(undoText({ restoredAt: at(2026, 11, 26), until: at(2027, 0, 2) })).toBe(
      'The data from before 26 December comes back. What you have now is kept for 7 days.'
    )
    const staged = { createdAt: at(2026, 11, 24), bytes: 1 }
    expect(stagedText({ ...staged, chats: 812, projects: 6, files: 143, prompts: 9 })).toBe(
      'From 24 December 2026: 812 chats, 6 projects, 143 files, 9 prompts.'
    )
    expect(stagedText({ ...staged, chats: 1204, projects: 1, files: 0, prompts: 1 })).toBe(
      'From 24 December 2026: 1,204 chats, 1 project, 0 files, 1 prompt.'
    )
  })
})
