// The words of the Data rows and their dialogs.
import type { ImportResult, Previous, Staged } from '@app/core/generated'

const count = (value: number): string => value.toLocaleString('en-US')

/** "1 chat", "1,204 chats". */
const counted = (value: number, one: string): string => `${count(value)} ${one}${value === 1 ? '' : 's'}`

const wereOrWas = (value: number): string => (value === 1 ? 'was' : 'were')

const gigabytes = (bytes: number): string =>
  (bytes / 1024 ** 3).toLocaleString('en-US', { minimumFractionDigits: 1, maximumFractionDigits: 1 })

/** How far a job is, 0 to 100; 0 while the total isn't known. */
export const percentOf = (done: number, total: number): number =>
  total > 0 ? Math.min(100, Math.floor((done / total) * 100)) : 0

/** "Backing up… 1.2 of 3.4 GB"; without the sizes while the total isn't known. */
export const sizeProgress = (doing: string, done: number, total: number): string =>
  total > 0 ? `${doing}… ${gigabytes(done)} of ${gigabytes(total)} GB` : `${doing}…`

const day = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'long' })
const fullDay = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'long', year: 'numeric' })

export const restoredText = ({ until }: Previous): string =>
  `Restored from a backup. What it replaced is kept until ${day.format(until)}.`

export const stagedText = ({ createdAt, chats, projects, files, prompts }: Staged): string =>
  `From ${fullDay.format(createdAt)}: ${counted(chats, 'chat')}, ${counted(projects, 'project')}, ` +
  `${counted(files, 'file')}, ${counted(prompts, 'prompt')}.`

export const undoText = ({ restoredAt }: Previous): string =>
  `The data from before ${day.format(restoredAt)} comes back. What you have now is kept for 7 days.`

export function importedText({ imported, existing, unreadable }: ImportResult): string {
  const parts: string[] = []
  if (imported > 0) {
    parts.push(`${counted(imported, 'chat')} imported.`)
    if (existing > 0) parts.push(`${count(existing)} ${wereOrWas(existing)} here already.`)
  } else if (existing > 0) {
    parts.push(`No new chats: ${count(existing)} ${wereOrWas(existing)} here already.`)
  } else {
    parts.push('No chats found in this file.')
  }
  if (unreadable > 0) parts.push(`${count(unreadable)} couldn't be read.`)
  return parts.join(' ')
}

export function cancelledImportText(result: ImportResult | undefined): string {
  const imported = result?.imported ?? 0
  return imported === 0
    ? 'Cancelled.'
    : `Cancelled. ${counted(imported, 'chat')} ${wereOrWas(imported)} imported before that.`
}
