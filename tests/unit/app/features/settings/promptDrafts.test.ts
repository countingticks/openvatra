import { describe, expect, it } from 'vitest'
import { textLength } from '@app/features/settings/promptDrafts'

describe('textLength', () => {
  it.each([
    ['nothing', '', 0],
    ['plain text', 'abc', 3],
    ['the text without the space around it', ' \n abc \n\n', 3],
    ['the space inside it', 'a b\nc', 5],
    ['an emoji as one character', '😀😀', 2],
    ['a Windows line break as one', 'a\r\nb', 3]
  ])('counts %s', (_name, text, length) => {
    expect(textLength(text)).toBe(length)
  })
})
