// @vitest-environment node
import { createCanvas, loadImage } from '@napi-rs/canvas'
import { existsSync } from 'node:fs'
import { mkdir, mkdtemp, readdir, readFile, rm, stat, utimes, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { dirname, join } from 'node:path'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { drawScans } from '../../../scripts/drawScans.mjs'
import { minimalPdf, scannedPdf } from '../../e2e/pdfFixture'

let set: string
let lines: string[]

beforeEach(async () => {
  set = await mkdtemp(join(tmpdir(), 'ocr-set-'))
  lines = []
})

afterEach(async () => {
  await rm(set, { recursive: true, force: true })
})

const draw = (): Promise<void> => drawScans(set, (line) => lines.push(line))

async function put(name: string, data: Buffer | string): Promise<void> {
  await mkdir(dirname(join(set, name)), { recursive: true })
  await writeFile(join(set, name), data)
}

/** A picture with a black square on white, or nothing at all. */
function picture(width: number, height: number, type: 'jpeg' | 'png', empty = false): Buffer {
  const canvas = createCanvas(width, height)
  const context = canvas.getContext('2d')
  if (!empty) {
    context.fillStyle = 'white'
    context.fillRect(0, 0, width, height)
    context.fillStyle = 'black'
    context.fillRect(10, 10, 100, 100)
  }
  return type === 'png' ? canvas.toBuffer('image/png') : canvas.toBuffer('image/jpeg')
}

/** The size of a drawing and its darkest value. */
async function drawing(name: string): Promise<{ size: number[]; darkest: number }> {
  const image = await loadImage(await readFile(join(set, 'drawn', name)))
  const canvas = createCanvas(image.width, image.height)
  const context = canvas.getContext('2d')
  context.drawImage(image, 0, 0)
  const { data } = context.getImageData(0, 0, image.width, image.height)
  let darkest = 255
  for (let i = 0; i < data.length; i += 4) darkest = Math.min(darkest, data[i])
  return { size: [image.width, image.height], darkest }
}

const drawnFiles = async (): Promise<string[]> => {
  if (!existsSync(join(set, 'drawn'))) return []
  const names = await readdir(join(set, 'drawn'), { recursive: true })
  return names
    .map((name) => name.replaceAll('\\', '/'))
    .filter((name) => name.includes('.'))
    .sort()
}

describe('drawScans', () => {
  it('draws every page of a PDF at 200 dpi', async () => {
    await put('scans/ro/a.pdf', minimalPdf(['one', 'two']))

    await draw()

    expect(await drawnFiles()).toEqual(['scans/ro/a-1.jpg', 'scans/ro/a-2.jpg'])
    for (const name of ['scans/ro/a-1.jpg', 'scans/ro/a-2.jpg']) {
      const page = await drawing(name)
      // 612 x 792 points.
      expect(page.size).toEqual([1700, 2200])
      expect(page.darkest).toBeLessThan(128)
    }
    expect(lines).toEqual([])
    // The first drawing also loads pdf.js, which is slow while every other check runs.
  }, 20_000)

  it('draws the first five pages and says how many are left out', async () => {
    await put('scans/ro/a.pdf', minimalPdf(['1', '2', '3', '4', '5', '6']))

    await draw()

    expect(await drawnFiles()).toEqual([1, 2, 3, 4, 5].map((n) => `scans/ro/a-${n}.jpg`))
    expect(lines).toEqual([expect.stringContaining('1 left out')])
  })

  it('leaves out an empty page and keeps the numbers of the others', async () => {
    await put('scans/ro/table/a.pdf', minimalPdf(['one', '', 'three']))

    await draw()

    expect(await drawnFiles()).toEqual(['scans/ro/table/a-1.jpg', 'scans/ro/table/a-3.jpg'])
    expect(lines).toEqual([expect.stringMatching(/a\.pdf: page 2 /)])
  })

  it('makes a large picture smaller, leaves a small one and puts white behind a transparent one', async () => {
    await put('scans/en/large.jpg', picture(4000, 3000, 'jpeg'))
    await put('scans/en/small.JPEG', picture(800, 600, 'jpeg'))
    await put('scans/en/clear.png', picture(300, 200, 'png', true))

    await draw()

    expect((await drawing('scans/en/large.jpg')).size).toEqual([2339, 1754])
    expect((await drawing('scans/en/small.jpg')).size).toEqual([800, 600])
    expect((await drawing('scans/en/clear.jpg')).darkest).toBeGreaterThan(250)
  })

  it('draws again only a newer scan and deletes the page of a deleted one', async () => {
    await put('scans/ro/a.pdf', scannedPdf(picture(600, 800, 'jpeg'), 600, 800))
    await put('scans/ro/b.jpg', picture(300, 200, 'jpeg'))
    await draw()
    const drawn = join(set, 'drawn/scans/ro/a-1.jpg')
    const later = new Date(Date.now() + 3_600_000)
    await utimes(drawn, later, later)
    const time = (await stat(drawn)).mtimeMs

    await draw()
    expect((await stat(drawn)).mtimeMs).toBe(time)

    const latest = new Date(later.getTime() + 3_600_000)
    await utimes(join(set, 'scans/ro/a.pdf'), latest, latest)
    await rm(join(set, 'scans/ro/b.jpg'))
    await draw()

    expect((await stat(drawn)).mtimeMs).not.toBe(time)
    expect(await drawnFiles()).toEqual(['scans/ro/a-1.jpg'])
  })

  it('refuses two scans that give the same page before drawing anything', async () => {
    await put('pages/p.jpg', picture(300, 200, 'jpeg'))
    await put('scans/ro/a.jpg', picture(300, 200, 'jpeg'))
    await put('scans/ro/A.png', picture(300, 200, 'png'))

    await expect(draw()).rejects.toThrow(/scans\/ro\/a\.(jpg|png).*scans\/ro\/A\.(jpg|png)/i)
    expect(await drawnFiles()).toEqual([])
  })

  it('draws the pictures of pages and never changes that folder', async () => {
    const jpeg = picture(300, 200, 'jpeg')
    await put('pages/ro01.jpg', jpeg)
    await put('pages/ro01.txt', 'the text')

    await draw()
    await draw()

    expect(await drawnFiles()).toEqual(['pages/ro01.jpg'])
    expect((await readdir(join(set, 'pages'))).sort()).toEqual(['ro01.jpg', 'ro01.txt'])
    expect(await readFile(join(set, 'pages/ro01.jpg'))).toEqual(jpeg)
    expect(await readFile(join(set, 'pages/ro01.txt'), 'utf8')).toBe('the text')
  })

  it('names what it can not draw and draws the rest', async () => {
    await put('scans/ro/broken.pdf', 'not a PDF')
    await put('scans/ro/phone.heic', 'heic')
    await put('scans/loose.jpg', picture(300, 200, 'jpeg'))
    await put('scans/ro/good.jpg', picture(300, 200, 'jpeg'))

    await draw()

    expect(await drawnFiles()).toEqual(['scans/ro/good.jpg'])
    expect(lines).toHaveLength(3)
    expect(lines).toEqual(
      expect.arrayContaining([
        expect.stringMatching(/^scans\/ro\/broken\.pdf: /),
        expect.stringMatching(/^scans\/ro\/phone\.heic: .*JPEG, PNG or PDF/),
        expect.stringMatching(/^scans\/loose\.jpg: /)
      ])
    )
  })
})
