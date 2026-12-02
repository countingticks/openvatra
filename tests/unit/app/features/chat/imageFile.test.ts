import { describe, expect, it } from 'vitest'
import { encodedType, fitSize, hasAlpha, isImageFile } from '@app/features/chat/imageFile'

describe('fitSize', () => {
  it.each([
    [3136, 1000, 1568, 500],
    [1000, 800, 1000, 800],
    [1, 5000, 1, 1568],
    [5000, 1, 1568, 1]
  ])('%i x %i becomes %i x %i', (w, h, width, height) => {
    expect(fitSize(w, h)).toEqual({ width, height })
  })
})

describe('hasAlpha', () => {
  it('is false when every pixel is opaque and true when one is not', () => {
    expect(hasAlpha(new Uint8ClampedArray([1, 2, 3, 255, 4, 5, 6, 255]))).toBe(false)
    expect(hasAlpha(new Uint8ClampedArray([1, 2, 3, 255, 4, 5, 6, 254]))).toBe(true)
  })
})

describe('encodedType', () => {
  it.each([
    ['a.JPG', true, 'image/jpeg'],
    ['a.png', true, 'image/png'],
    ['a.png', false, 'image/jpeg'],
    ['a.webp', true, 'image/png']
  ] as const)('%s with alpha %s is %s', (name, alpha, type) => {
    expect(encodedType(name, alpha)).toBe(type)
  })
})

describe('isImageFile', () => {
  it.each([
    ['a.PNG', true],
    ['b.jpeg', true],
    ['c.webp', true],
    ['d.gif', false],
    ['e.png.txt', false]
  ])('%s is %s', (name, expected) => {
    expect(isImageFile(name)).toBe(expected)
  })
})
