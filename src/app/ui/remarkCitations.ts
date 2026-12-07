import type { Nodes, PhrasingContent, Root, RootContent } from 'mdast'

/** A numbered source of the answer's search, as `[n]` in the text refers to it. */
export interface Citation {
  n: number
  url: string
  title: string
}

// "[1]", "[1, 2]", "[1,2,3]": numbers of one or two digits; a range or a letter is not a citation.
const group = /\[(\d{1,2}(?:\s*,\s*\d{1,2})*)\]/g

const cite = (n: number): PhrasingContent => ({
  type: 'emphasis',
  children: [{ type: 'text', value: String(n) }],
  // An emphasis node becomes the `cite` element; Markdown's `cite` component renders it as a link.
  data: { hName: 'cite', hProperties: { dataN: n } }
})

/** The nodes one text becomes: its `[n]` groups with each number a cite node; null when it has none. */
function split(value: string): PhrasingContent[] | null {
  const out: PhrasingContent[] = []
  let from = 0
  for (const match of value.matchAll(group)) {
    const numbers = match[1].split(',').map((part) => Number(part.trim()))
    if (numbers.some((n) => n < 1)) continue
    const start = match.index + 1
    if (start > from) out.push({ type: 'text', value: value.slice(from, start) })
    // The commas and spaces between the numbers stay text.
    const separators = match[1].split(/\d{1,2}/)
    numbers.forEach((n, i) => {
      out.push(cite(n))
      if (separators[i + 1]) out.push({ type: 'text', value: separators[i + 1] })
    })
    from = start + match[1].length
  }
  if (out.length === 0) return null
  if (from < value.length) out.push({ type: 'text', value: value.slice(from) })
  return out
}

function walk(node: Nodes): void {
  if (!('children' in node) || node.type === 'link' || node.type === 'linkReference') return
  const parent = node as { children: RootContent[] }
  const merged: RootContent[] = []
  for (const child of parent.children) {
    const last = merged[merged.length - 1]
    // Neighbouring texts are one text to read: remark may cut "[1]" at a bracket.
    if (child.type === 'text' && last?.type === 'text') last.value += child.value
    else merged.push(child.type === 'text' ? { ...child } : child)
  }
  const children: RootContent[] = []
  for (const child of merged) {
    const parts = child.type === 'text' ? split(child.value) : null
    if (parts) children.push(...parts)
    else {
      walk(child)
      children.push(child)
    }
  }
  parent.children = children
}

/** Remark plugin: turns the `[n]` of a model's text into `cite` elements; code and links are left as written. */
export function remarkCitations(): (tree: Root) => void {
  return (tree) => walk(tree)
}
