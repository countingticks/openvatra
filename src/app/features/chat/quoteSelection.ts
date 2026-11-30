export const maxQuoteChars = 4000
export const maxReplyChars = 4000

const quoteElement = (node: Node | null): Element | null =>
  (node instanceof Element ? node : (node?.parentElement ?? null))?.closest('[data-quote]') ?? null

const elementOf = (node: Node): Element | null => (node instanceof Element ? node : node.parentElement)

const texOf = (formula: Element): string =>
  formula.querySelector('annotation[encoding="application/x-tex"]')?.textContent ?? ''

/** The formula a range edge lies in: its display wrapper when it has one. */
const formulaAround = (node: Node): Element | null => {
  const el = elementOf(node)
  return el?.closest('.katex-display') ?? el?.closest('.katex') ?? null
}

/**
 * The selection's text. A rendered formula would copy as doubled glyphs (MathML plus HTML), so a selection that
 * touches one is read from a copy of its range where each formula is its TeX: `$$…$$` for a display, `$…$` inline.
 */
function selectedText(selection: Selection): string {
  const range = selection.getRangeAt(0)
  const formulas = Array.from(document.querySelectorAll('.katex'))
  if (!formulas.some((formula) => range.intersectsNode(formula))) return selection.toString()
  const copy = range.cloneRange()
  const first = formulaAround(range.startContainer)
  if (first) copy.setStartBefore(first)
  const last = formulaAround(range.endContainer)
  if (last) copy.setEndAfter(last)
  const fragment = copy.cloneContents()
  for (const display of Array.from(fragment.querySelectorAll('.katex-display'))) {
    display.replaceWith(document.createTextNode(`$$${texOf(display)}$$`))
  }
  for (const inline of Array.from(fragment.querySelectorAll('.katex'))) {
    inline.replaceWith(document.createTextNode(`$${texOf(inline)}$`))
  }
  // Laid out, so block breaks survive in innerText; jsdom has no innerText.
  const host = document.createElement('div')
  host.style.cssText = 'position: fixed; left: -10000px; white-space: pre-wrap'
  host.append(fragment)
  document.body.append(host)
  try {
    return host.innerText ?? host.textContent ?? ''
  } finally {
    host.remove()
  }
}

/**
 * The selected text when the selection lies inside one [data-quote] element within container: trimmed,
 * null when collapsed, blank, outside, or spanning two messages.
 */
export function quotableText(selection: Selection | null, container: HTMLElement): string | null {
  if (!selection || selection.isCollapsed) return null
  const start = quoteElement(selection.anchorNode)
  const end = quoteElement(selection.focusNode)
  if (start === null || start !== end || !container.contains(start)) return null
  const text = selectedText(selection).trim()
  return text === '' ? null : text
}
