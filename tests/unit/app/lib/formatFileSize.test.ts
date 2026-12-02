import { describe, expect, it } from 'vitest'
import { formatFileSize } from '@app/lib/formatFileSize'

describe('formatFileSize', () => {
  it.each([
    [512, '512 B'],
    [2048, '2 KB'],
    [3_565_158, '3.4 MB'],
    [2_097_152, '2 MB']
  ])('%i bytes is %s', (bytes, expected) => {
    expect(formatFileSize(bytes)).toBe(expected)
  })
})
