// Words and the status dot for models, used by the model button and its popover.
import type { Choice } from '@app/core/generated'
import type { ModelInfo } from '@app/core/types'
import { ipcErrorText } from '@app/lib/ipcErrorText'

/** A memory total in whole GB: 12282 MiB → 12. */
export function wholeGigabytes(bytes: number): number {
  return Math.round(bytes / 1024 ** 3)
}

/** An amount of memory in GB with one decimal and no unit: "4.6". */
export function oneDecimal(bytes: number): string {
  return (bytes / 1024 ** 3).toFixed(1)
}

export function formatSize(bytes: number): string {
  const gigabytes = bytes / 1024 ** 3
  if (gigabytes >= 1) return `${gigabytes.toFixed(1)} GB`
  return `${Math.max(1, Math.round(bytes / 1024 ** 2))} MB`
}

const cacheNames: Record<string, string> = { f16: 'Full', q8_0: 'Half', q4_0: 'Quarter' }

/** The cache pair Auto picked: "Full", "Half", "Quarter", "Half / Quarter"; undefined for anything else. */
export function kvCacheNote(choice: Choice | undefined): string | undefined {
  const { cacheK, cacheV } = choice ?? {}
  if (cacheK && cacheK === cacheV) return cacheNames[cacheK]
  if (cacheK === 'q8_0' && cacheV === 'q4_0') return 'Half / Quarter'
  return undefined
}

export const contextMin = 2048
export const contextMax = 1048576

/** A whole number typed in digits only (spaces around it allowed) inside min to max, both included; else undefined. */
export function parseWhole(text: string, min: number, max: number): number | undefined {
  if (!/^\d+$/.test(text.trim())) return undefined
  const value = Number(text)
  return value >= min && value <= max ? value : undefined
}

/** 32768 → "32k", 1048576 → "1M"; a size that is not a multiple of 1024 keeps its digits ("50,000"). */
export function shortContext(tokens: number): string {
  if (tokens === 1048576) return '1M'
  return tokens % 1024 === 0 ? `${tokens / 1024}k` : tokens.toLocaleString('en-US')
}

/**
 * The short reason a model's load error shows on its menu row. The texts are core's: `crashedMessage` in
 * core/internal/provider/llamacpp/llamacpp.go and the sentences in core/internal/engine/llamaserver/diagnose.go.
 */
export function shortReason(error: string): string {
  if (error === 'The model stopped unexpectedly.') return 'Stopped'
  if (error.startsWith('The GPU ran out of memory') || error.startsWith('The PC ran out of memory')) {
    return 'Not enough memory'
  }
  if (error === 'The model took too long to load.') return 'Timed out'
  return 'Failed to load'
}

/** "32k context"; undefined without a context choice. */
export function pickerDetail(model: ModelInfo): string | undefined {
  return model.context ? `${shortContext(model.context.context)} context` : undefined
}

/**
 * Classes for a model's dot (decision 13): ready = brand; loading = pulsing brand; error = destructive; else a
 * hollow ring. Always shown next to words, so colour is never the only signal.
 */
export function stateDot(state: ModelInfo['state']): string {
  switch (state) {
    case 'loading':
      // The app's global motion rule (data-motion on <html>) stops the pulse.
      return 'animate-pulse bg-brand'
    case 'ready':
      return 'bg-brand'
    case 'error':
      return 'bg-destructive'
    default:
      return 'ring-[1.5px] ring-inset ring-muted-foreground'
  }
}

const unreachable = new Set(['FETCH_ERROR', 'TIMEOUT_ERROR', 'PARSING_ERROR'])

/** A CoreQueryError's sentence, or null when the error is not one. */
function coreReason(error: unknown): string | null {
  if (typeof error !== 'object' || error === null || !('status' in error)) return null
  const { status } = error as { status: unknown }
  if (typeof status === 'number') {
    const { data } = error as { data?: { message?: unknown } }
    return typeof data?.message === 'string' ? data.message : null
  }
  if (status === 'CORE_UNAVAILABLE') return 'The models service is not running'
  if (typeof status === 'string' && unreachable.has(status)) return 'Could not reach the models service'
  return null
}

/** A short sentence for a failed action: core's message, an IPC error's text, or a fixed one. */
export function failureReason(error: unknown): string {
  const fromCore = coreReason(error)
  if (fromCore !== null) return fromCore
  return ipcErrorText(error)
}

/** core's error code from a failed call ("not_enough_space"); null when core didn't answer with one. */
export function failureCode(error: unknown): string | null {
  if (typeof error !== 'object' || error === null || !('status' in error)) return null
  const { status, data } = error as { status: unknown; data?: { error?: unknown } }
  return typeof status === 'number' && typeof data?.error === 'string' ? data.error : null
}
