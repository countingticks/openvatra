import { describe, expect, it } from 'vitest'
import { normalizeMath } from '@app/ui/normalizeMath'

describe('normalizeMath', () => {
  it.each<[string, string, string]>([
    ['single dollars', '$x^2$', '$$x^2$$'],
    ['inline parens', '\\(x\\)', '$$x$$'],
    ['inline parens with spaces', '\\( x \\)', '$$x$$'],
    ['brackets alone', '\\[x\\]', '$$\nx\n$$'],
    ['brackets indented', '  \\[ x \\]', '  $$\nx\n  $$'],
    ['double dollars alone', '$$ E = mc^2 $$', '$$\nE = mc^2\n$$'],
    ['double dollars inline', 'see $$a$$ here', 'see $$a$$ here'],
    ['double dollars multi-line', '$$\na\n$$', '$$\na\n$$'],
    ['currency pair', 'costs $5 and $10', 'costs $5 and $10'],
    ['currency range', 'between $5 and $10.', 'between $5 and $10.'],
    ['currency thousands', '$20,000 and $30,000', '$20,000 and $30,000'],
    ['space after opener', '$ x$', '$ x$'],
    ['escaped dollar', '\\$5', '\\$5'],
    ['escaped backslashes', '\\\\(x\\\\)', '\\\\(x\\\\)'],
    ['unmatched backtick', '`a $x$', '`a $$x$$'],
    ['inline code', '`$x$`', '`$x$`'],
    ['code then math', '`a` and $x$', '`a` and $$x$$'],
    ['fenced block', '```\n$x$\n$$\n```', '```\n$x$\n$$\n```'],
    ['unclosed double dollars', '$$\nx', '\\$\\$\nx'],
    ['two paragraphs', '$a$\n\n$b$', '$$a$$\n\n$$b$$'],
    ['pair across a blank line', '$a\n\nb$', '$a\n\nb$'],
    ['plain text', 'just text', 'just text']
  ])('%s', (_name, input, output) => {
    expect(normalizeMath(input)).toBe(output)
  })
})
