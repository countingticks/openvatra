import type { TranscriptEntry } from './runView'

export interface FindMatch {
  /** A `TranscriptEntry` key. */
  key: string
  /** The match's number (from 0) within that entry's text. */
  index: number
}

export const findMinLength = 2

/** The text a find searches in an entry, as written (reasoning and everything but inputs and answers left out). */
function entryText(entry: TranscriptEntry): string {
  switch (entry.kind) {
    case 'input':
      return [
        ...entry.quotes.flatMap((quote) => (quote.reply ? [quote.text, quote.reply] : [quote.text])),
        entry.text
      ].join('\n')
    case 'answer':
      return entry.parts
        .filter((part) => part.kind === 'text')
        .map((part) => part.text)
        .join('')
    default:
      return ''
  }
}

/** Where each non-overlapping, case-insensitive occurrence of `query` starts in `text`, left to right. */
function starts(text: string, query: string): number[] {
  const needle = query.trim().toLowerCase()
  if (needle.length < findMinLength) return []
  const haystack = text.toLowerCase()
  const out: number[] = []
  for (let at = haystack.indexOf(needle); at >= 0; at = haystack.indexOf(needle, at + needle.length)) {
    out.push(at)
  }
  return out
}

/** Every match of `query` over the entries' text, in entry order then text order. */
export function findMatches(entries: TranscriptEntry[], query: string): FindMatch[] {
  return entries.flatMap((entry) =>
    starts(entryText(entry), query).map((_, index) => ({ key: entry.key, index }))
  )
}

/** The matches of `query` in the text `root` renders, as ranges that may start and end in different text nodes. */
export function textRanges(root: Element, query: string): Range[] {
  const length = query.trim().length
  if (length < findMinLength) return []
  const nodes: { node: Text; from: number }[] = []
  let text = ''
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT)
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    if (node.parentElement?.closest('.katex')) continue
    nodes.push({ node: node as Text, from: text.length })
    text += node.nodeValue ?? ''
  }
  // The last node starting at or before the offset; an end offset on a boundary belongs to the earlier node.
  const locate = (offset: number, end: boolean): { node: Text; offset: number } => {
    let found = nodes[0]
    for (const candidate of nodes) {
      if (end ? candidate.from >= offset : candidate.from > offset) break
      found = candidate
    }
    return { node: found.node, offset: offset - found.from }
  }
  return starts(text, query).map((at) => {
    const range = document.createRange()
    const from = locate(at, false)
    const to = locate(at + length, true)
    range.setStart(from.node, from.offset)
    range.setEnd(to.node, to.offset)
    return range
  })
}

/** Opens the collapsed code blocks between `node` and `root`, through their Expand buttons. */
export function openCollapsed(node: Node, root: Element): void {
  for (
    let el = node instanceof Element ? node : node.parentElement;
    el && el !== root;
    el = el.parentElement
  ) {
    if (el.getAttribute('data-state') !== 'collapsed' || !el.id) continue
    const button = Array.from(root.querySelectorAll('button[aria-controls]')).find(
      (candidate) => candidate.getAttribute('aria-controls') === el.id
    )
    if (button instanceof HTMLElement) button.click()
  }
}
