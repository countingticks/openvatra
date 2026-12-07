// The words under and above an answer: its stats line, its thinking label, and what Copy takes.
import type { MessagePart, MessageStats, SearchProgress, WebSearch } from '@app/core/generated'

/** What the live answer says while it searches. */
export function searchProgressLine(search: { stage: SearchProgress['stage']; pages: number }): string {
  if (search.stage === 'queries') return 'Writing searches…'
  if (search.stage === 'searching') return 'Searching…'
  return `Reading ${search.pages} ${search.pages === 1 ? 'page' : 'pages'}…`
}

/** The addresses an answer that searched may link to: the pages its search found (none when it failed). */
export function sourceUrls(search: WebSearch): string[] {
  return search.sources.map((source) => source.url)
}

/** A source's site: its host without a leading "www."; a string that is not a URL comes back as given. */
export function siteOf(url: string): string {
  try {
    return new URL(url).hostname.replace(/^www\./, '')
  } catch {
    return url
  }
}

/** "38 tok/s · 412 in · 286 out · 7.5 s"; estimated counts get a "~", and no speed is left out. */
export function statsLine(stats: MessageStats): string {
  const count = (n: number): string => `${stats.exact ? '' : '~'}${n}`
  const speed = Math.round(stats.tokensPerSecond)
  return [
    ...(speed > 0 ? [`${speed} tok/s`] : []),
    `${count(stats.promptTokens)} in`,
    `${count(stats.answerTokens)} out`,
    `${(stats.durationMs / 1000).toFixed(1)} s`
  ].join(' · ')
}

/** "38 tok/s", or "" when the speed rounds to 0. */
export function speedText(stats: MessageStats): string {
  const speed = Math.round(stats.tokensPerSecond)
  return speed > 0 ? `${speed} tok/s` : ''
}

/** The thinking disclosure's label once the answer is done. */
export function thoughtLabel(reasoningMs: number | undefined): string {
  if (!reasoningMs) return 'Thoughts'
  return `Thought for ${Math.max(1, Math.round(reasoningMs / 1000))} s`
}

/** What Copy puts on the clipboard: the answer's text, never its reasoning. */
export function answerCopyText(parts: MessagePart[]): string {
  return parts
    .filter((part) => part.kind === 'text')
    .map((part) => part.text)
    .join('')
}
