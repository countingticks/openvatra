// Words and the status dot for models, used by the model button and its popover.
import { CircleCheck, Gauge, TriangleAlert, type LucideIcon } from 'lucide-react'
import type { Choice } from '@app/core/generated'
import type { ModelInfo } from '@app/core/types'

/** The icon and colour of each fit; always shown next to its word (fitWords), so colour is never the only signal. */
export const fitLook: Record<Exclude<Choice['fit'], 'unknown'>, { icon: LucideIcon; colour: string }> = {
  fits: { icon: CircleCheck, colour: 'text-success' },
  slower: { icon: Gauge, colour: 'text-warning' },
  tooBig: { icon: TriangleAlert, colour: 'text-destructive' }
}

/** A Download button in the soft brand tint. */
export const softButton = 'bg-soft text-soft-foreground hover:bg-soft/70'

export function formatSize(bytes: number): string {
  const gigabytes = bytes / 1024 ** 3
  if (gigabytes >= 1) return `${gigabytes.toFixed(1)} GB`
  return `${Math.max(1, Math.round(bytes / 1024 ** 2))} MB`
}

/** A context size in tokens: 32768 → "32K"; a size that is not a multiple of 1024 keeps its digits. */
export function formatContext(tokens: number): string {
  return tokens % 1024 === 0 ? `${tokens / 1024}K` : tokens.toLocaleString('en-US')
}

export const contextMin = 2048
export const contextMax = 1048576

/** A context size typed by the user: a whole number inside the allowed range, or undefined. */
export function parseContext(text: string): number | undefined {
  if (!/^\d+$/.test(text.trim())) return undefined
  const size = Number(text)
  return size >= contextMin && size <= contextMax ? size : undefined
}

/** "Fits", "Slower", "Too big" or null for unknown: the word the fit line shows before fitHint's sentence. */
export function fitWords(fit: Choice['fit']): string | null {
  switch (fit) {
    case 'fits':
      return 'Fits'
    case 'slower':
      return 'Slower'
    case 'tooBig':
      return 'Too big'
    case 'unknown':
      return null
  }
}

type Speed = Choice['speed']

/** "fast", "usable", "slow"; null for unknown. */
export function speedWords(speed: Speed): string | null {
  return speed === 'unknown' ? null : speed
}

/** "About 35 tokens per second (estimate)"; the number is a whole number, at least 1. */
export function speedTitle(tokensPerSecond: number, source: 'estimate' | 'measured'): string {
  const tokens = Math.max(1, Math.round(tokensPerSecond))
  return `About ${tokens} ${tokens === 1 ? 'token' : 'tokens'} per second (${source})`
}

export interface FitFacts {
  /** The memory facts, e.g. "6.1 of 12.0 GB GPU"; for unknown "Memory use can't be estimated". */
  facts: string
  /** "42 tok/s" (measured) or "~42 tok/s" (estimate); '' when left out. */
  speed: string
  /** The full sentence, for the line's title. */
  detail: string
}

/**
 * What a context size and placement would mean for this PC, split for one short line plus a full sentence.
 * speculative: the model loads with Faster answers on (its stored setting is not 'off').
 */
export function fitFacts(choice: Choice, gpuTotalBytes: number | null, speculative = false): FitFacts {
  const detail = fitHint(choice, gpuTotalBytes, speculative)
  const vram = formatSize(choice.vramBytes)
  const ram = formatSize(choice.ramBytes)
  let facts: string
  switch (choice.fit) {
    case 'fits': {
      if (gpuTotalBytes === null) {
        facts = `${vram} GPU`
        break
      }
      const total = formatSize(gpuTotalBytes)
      const shortVram = vram.endsWith(' GB') && total.endsWith(' GB') ? vram.slice(0, -3) : vram
      facts = `${shortVram} of ${total} GPU`
      break
    }
    case 'slower':
      facts =
        choice.placement === 'experts' || choice.placement === 'layers'
          ? `${vram} GPU + ${ram} RAM`
          : `${ram} RAM`
      break
    case 'tooBig':
      facts = choice.placement === 'cpu' ? `needs ${ram} RAM` : `needs ${vram} GPU + ${ram} RAM`
      break
    case 'unknown':
      facts = "Memory use can't be estimated"
      break
  }
  const tokens = Math.max(1, Math.round(choice.tokensPerSecond))
  const speed =
    choice.fit === 'tooBig' || choice.fit === 'unknown' || choice.tokensPerSecond <= 0
      ? ''
      : `${choice.speedSource === 'measured' ? '' : '~'}${tokens} tok/s`
  return { facts, speed, detail }
}

function fitHint(choice: Choice, gpuTotalBytes: number | null, speculative: boolean): string {
  let line = fitLine(choice, gpuTotalBytes)
  if (choice.fit === 'unknown') return line
  const { gpuExpertLayers = 0, expertLayers = 0 } = choice
  if (choice.placement === 'experts' && gpuExpertLayers > 0 && expertLayers > 0) {
    line += ` · ${gpuExpertLayers} of ${expertLayers} expert layers on the GPU`
  }
  const measured = choice.source === 'measured' ? ' · measured' : ''
  const tokens = Math.max(1, Math.round(choice.tokensPerSecond))
  const estimate = choice.speedSource === 'estimate' ? ' (estimate)' : ''
  const speed =
    choice.tokensPerSecond > 0
      ? ` · about ${tokens} ${tokens === 1 ? 'token' : 'tokens'} per second${estimate}`
      : ''
  // A speed measured while Faster answers was on says so: it is not what the model does without it.
  const basis =
    speculative && choice.speedSource === 'measured' && choice.tokensPerSecond > 0
      ? ' on your recent answers'
      : ''
  return line + measured + speed + basis
}

function fitLine(choice: Choice, gpuTotalBytes: number | null): string {
  const prefix = `${formatContext(choice.context)} tokens${choice.capped ? " (the model's maximum)" : ''}`
  const vram = formatSize(choice.vramBytes)
  const ram = formatSize(choice.ramBytes)
  switch (choice.fit) {
    case 'fits':
      return `${prefix} · fits on your GPU (${gpuTotalBytes === null ? vram : `${vram} of ${formatSize(gpuTotalBytes)}`})`
    case 'slower':
      if (choice.placement === 'experts')
        return `${prefix} · experts in RAM: slower · ${vram} GPU, ${ram} RAM`
      if (choice.placement === 'layers') {
        return `${prefix} · ${choice.layers} layers on the GPU: slower · ${vram} GPU, ${ram} RAM`
      }
      return `${prefix} · CPU only: slower · ${ram} RAM`
    case 'tooBig':
      return `${prefix} · too big for this PC · needs ${choice.placement === 'cpu' ? `${ram} RAM` : `${vram} GPU, ${ram} RAM`}`
    case 'unknown':
      return `${prefix} · memory use can't be estimated for this model`
  }
}

/** 32768 → "32k"; a size that is not a multiple of 1024 keeps its digits ("50,000"). */
export function shortContext(tokens: number): string {
  return tokens % 1024 === 0 ? `${tokens / 1024}k` : tokens.toLocaleString('en-US')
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
  // Electron puts "Error invoking remote method '…': Error: " in front of main's message; people need only the end.
  const message = error instanceof Error ? error.message : String(error)
  return message.replace(/^Error invoking remote method '[^']*': (?:Error: )?/, '')
}
