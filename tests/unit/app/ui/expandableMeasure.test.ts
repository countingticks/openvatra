import { describe, expect, it } from 'vitest'
import { collapseTarget, measureLines, scrollParent } from '@app/ui/expandableMeasure'

function box(scrollHeight: number, lineHeight: string): HTMLElement {
  const el = document.createElement('div')
  el.style.lineHeight = lineHeight
  Object.defineProperty(el, 'scrollHeight', { value: scrollHeight })
  return el
}

describe('measureLines', () => {
  it('divides the content height by the line height', () => {
    expect(measureLines(box(210, '21px'))).toBe(10)
  })

  it.each(['normal', ''])('measures 0 for a %j line height', (lineHeight) => {
    expect(measureLines(box(210, lineHeight))).toBe(0)
  })
})

describe('collapseTarget', () => {
  it('moves the button up by the removed height when the region is whole on screen', () => {
    expect(collapseTarget({ visibleTop: 0, cutTop: 300, buttonTop: 1000, removed: 800 })).toBe(200)
  })

  it('keeps the button where it was when the clip edge is far above the view', () => {
    expect(collapseTarget({ visibleTop: 0, cutTop: -1000, buttonTop: 600, removed: 800 })).toBe(600)
  })

  it('moves the button up by the part of the removal that is in view', () => {
    expect(collapseTarget({ visibleTop: 0, cutTop: -300, buttonTop: 600, removed: 800 })).toBe(100)
  })
})

describe('scrollParent', () => {
  it('finds the ancestor that scrolls vertically', () => {
    const outer = document.createElement('div')
    outer.style.overflowY = 'auto'
    const inner = document.createElement('div')
    const leaf = document.createElement('div')
    outer.append(inner)
    inner.append(leaf)
    document.body.append(outer)

    expect(scrollParent(leaf)).toBe(outer)
    outer.remove()
  })

  it('returns null without one', () => {
    const leaf = document.createElement('div')
    document.body.append(leaf)

    expect(scrollParent(leaf)).toBeNull()
    leaf.remove()
  })
})
