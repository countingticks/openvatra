import { stepFence, type Fence } from './splitLive'

const blankRe = /^[ \t]*$/
const spaceRe = /[ \t\r\n]/
const onlyBlanksRe = /^[ \t\r]*$/

/** The closing `$$` of a pair opened before `from`, or -1. */
function findDouble(s: string, from: number): number {
  for (let j = from; j < s.length; j++) {
    if (s[j] === '\\') j++
    else if (s[j] === '$' && s[j + 1] === '$') return j
  }
  return -1
}

/** Pandoc's rule: preceded by a non-space, not followed by a digit, not escaped. */
function findSingle(s: string, from: number): number {
  for (let j = from; j < s.length; j++) {
    if (s[j] === '\\') j++
    else if (s[j] === '$') {
      if (s[j + 1] === '$') j++
      else if (!spaceRe.test(s[j - 1]) && !/\d/.test(s[j + 1] ?? '')) return j
    }
  }
  return -1
}

/** The end of the next backtick run of exactly `length`, or -1. */
function closingBacktickRun(s: string, from: number, length: number): number {
  let j = from
  while (j < s.length) {
    if (s[j] !== '`') {
      j++
      continue
    }
    let end = j
    while (s[end] === '`') end++
    if (end - j === length) return end
    j = end
  }
  return -1
}

/** A paragraph: math pairs rewritten to `$$…$$`, currency and unpaired delimiters left as text. */
function normalizeParagraph(s: string): string {
  let out = ''
  let i = 0
  // A pair opened at `open` and closed at `closeEnd`, written as a block when alone on its lines.
  const block = (open: number, closeEnd: number, content: string): string | undefined => {
    const lineStart = s.lastIndexOf('\n', open - 1) + 1
    const lineEnd = s.indexOf('\n', closeEnd)
    const before = s.slice(lineStart, open)
    const after = s.slice(closeEnd, lineEnd === -1 ? s.length : lineEnd)
    if (!onlyBlanksRe.test(before) || !onlyBlanksRe.test(after)) return undefined
    return `$$\n${content.trim()}\n${before}$$`
  }
  while (i < s.length) {
    const c = s[i]
    if (c === '`') {
      let end = i
      while (s[end] === '`') end++
      const close = closingBacktickRun(s, end, end - i)
      const stop = close === -1 ? end : close
      out += s.slice(i, stop)
      i = stop
    } else if (c === '\\') {
      const next = s[i + 1]
      const closer = next === '(' ? '\\)' : next === '[' ? '\\]' : undefined
      const close = closer ? s.indexOf(closer, i + 2) : -1
      const content = close === -1 ? '' : s.slice(i + 2, close)
      if (close !== -1 && content.trim() !== '') {
        out += (next === '[' ? block(i, close + 2, content) : undefined) ?? `$$${content.trim()}$$`
        i = close + 2
      } else {
        out += s.slice(i, i + 2)
        i += 2
      }
    } else if (c === '$' && s[i + 1] === '$') {
      const close = findDouble(s, i + 2)
      const content = close === -1 ? '' : s.slice(i + 2, close)
      if (close !== -1 && content.trim() !== '') {
        out += block(i, close + 2, content) ?? s.slice(i, close + 2)
        i = close + 2
      } else {
        out += '\\$\\$'
        i += 2
      }
    } else if (c === '$' && i + 1 < s.length && !spaceRe.test(s[i + 1])) {
      const close = findSingle(s, i + 1)
      if (close === -1) {
        out += c
        i++
      } else {
        out += `$$${s.slice(i + 1, close)}$$`
        i = close + 1
      }
    } else {
      out += c
      i++
    }
  }
  return out
}

/**
 * Rewrites the math an answer writes (`$x$`, `\(x\)`, `\[x\]`, `$$x$$`) to `$$…$$`, the one form remark-math reads
 * once single dollars are off, so "between $5 and $10" stays text. Code is left alone and no pair spans a blank
 * line, so a finished paragraph never changes as the answer grows.
 */
export function normalizeMath(text: string): string {
  if (!text.includes('$') && !text.includes('\\(') && !text.includes('\\[')) return text
  const out: string[] = []
  let fence: Fence | undefined
  let paragraph: string[] = []
  const flush = (): void => {
    if (paragraph.length) out.push(normalizeParagraph(paragraph.join('\n')))
    paragraph = []
  }
  for (const line of text.split('\n')) {
    const before = fence
    fence = stepFence(line.endsWith('\r') ? line.slice(0, -1) : line, fence)
    if (before || fence || blankRe.test(line)) {
      flush()
      out.push(line)
    } else paragraph.push(line)
  }
  flush()
  return out.join('\n')
}
