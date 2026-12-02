export const IMAGE_MAX_SIDE = 1568

const UNREADABLE = "This file couldn't be read."

/** A name the message box treats as an image: .png, .jpg, .jpeg or .webp, any case. */
export function isImageFile(name: string): boolean {
  return /\.(png|jpe?g|webp)$/i.test(name)
}

/**
 * The size an image is scaled to: the long side at most `max`, the ratio kept, rounded, never below 1, never
 * larger than the input.
 */
export function fitSize(
  width: number,
  height: number,
  max: number = IMAGE_MAX_SIDE
): { width: number; height: number } {
  const scale = Math.min(1, max / Math.max(width, height))
  return {
    width: Math.max(1, Math.round(width * scale)),
    height: Math.max(1, Math.round(height * scale))
  }
}

/** True when any pixel of RGBA data is not fully opaque. */
export function hasAlpha(data: Uint8ClampedArray): boolean {
  for (let i = 3; i < data.length; i += 4) if (data[i] !== 255) return true
  return false
}

/** What an image is re-encoded as: PNG when it is a .png or .webp with transparency, else JPEG. */
export function encodedType(name: string, alpha: boolean): 'image/png' | 'image/jpeg' {
  return alpha && /\.(png|webp)$/i.test(name) ? 'image/png' : 'image/jpeg'
}

export type PreparedImage = { ok: true; blob: Blob } | { ok: false; error: string }

/** Scales and re-encodes an image in a canvas; never rejects. */
export async function prepareImage(file: File): Promise<PreparedImage> {
  let bitmap: ImageBitmap | undefined
  try {
    // createImageBitmap applies the EXIF orientation.
    bitmap = await createImageBitmap(file)
    const size = fitSize(bitmap.width, bitmap.height)
    const canvas = document.createElement('canvas')
    canvas.width = size.width
    canvas.height = size.height
    const context = canvas.getContext('2d')
    if (!context) return { ok: false, error: UNREADABLE }
    context.drawImage(bitmap, 0, 0, size.width, size.height)
    const alpha =
      /\.(png|webp)$/i.test(file.name) && hasAlpha(context.getImageData(0, 0, size.width, size.height).data)
    const type = encodedType(file.name, alpha)
    const blob = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, type, 0.9))
    return blob ? { ok: true, blob } : { ok: false, error: UNREADABLE }
  } catch {
    return { ok: false, error: UNREADABLE }
  } finally {
    bitmap?.close()
  }
}
