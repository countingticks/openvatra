/** How many lines of text the content holds: its full height over its line height; 0 when that is unknown. */
export function measureLines(content: HTMLElement): number {
  const lineHeight = parseFloat(getComputedStyle(content).lineHeight)
  return Number.isFinite(lineHeight) && lineHeight > 0 ? content.scrollHeight / lineHeight : 0
}

/**
 * Where the Collapse button's viewport top should end up so it stays under the pointer when the part of the box
 * above the view is what shrinks. All inputs are viewport px read before the collapse; `removed` is the height
 * the collapse takes away.
 */
export function collapseTarget(at: {
  visibleTop: number
  cutTop: number
  buttonTop: number
  removed: number
}): number {
  const hiddenAbove = Math.min(Math.max(at.visibleTop - at.cutTop, 0), at.removed)
  return at.buttonTop - at.removed + hiddenAbove
}

/** The nearest ancestor that scrolls vertically. */
export function scrollParent(el: HTMLElement): HTMLElement | null {
  for (let node = el.parentElement; node; node = node.parentElement) {
    const overflowY = getComputedStyle(node).overflowY
    if (overflowY === 'auto' || overflowY === 'scroll') return node
  }
  return null
}
