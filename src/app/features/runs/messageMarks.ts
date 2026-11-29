import type { TranscriptEntry } from './runView'

export interface MessageMark {
  key: string
  /** The message's position in the entries. */
  index: number
  label: string
}

const maxLabel = 60

const firstLine = (text: string | undefined): string =>
  (text ?? '')
    .split('\n')
    .find((line) => line.trim() !== '')
    ?.trim() ?? ''

function labelOf(entry: Extract<TranscriptEntry, { kind: 'input' }>): string {
  const quote = entry.quotes[0]
  const line = firstLine(entry.text) || firstLine(quote?.reply) || firstLine(quote?.text)
  return line.length > maxLabel ? `${line.slice(0, maxLabel).trimEnd()}…` : line
}

/** One mark per message of the user's, follow-ups sent into a running turn included. */
export function messageMarks(entries: TranscriptEntry[]): MessageMark[] {
  const marks: MessageMark[] = []
  entries.forEach((entry, index) => {
    if (entry.kind === 'input') marks.push({ key: entry.key, index, label: labelOf(entry) })
  })
  return marks
}

/** The space between two dashes in px: roomy up to 40 marks, then squeezed so the rail fits half the view. */
export function markGap(count: number, height: number): number {
  if (count <= 40) return 8
  return Math.min(8, Math.max(3, Math.floor((height * 0.5 - 2 * count) / (count - 1))))
}
