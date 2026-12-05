import { useGetEnginesQuery, type EnginesBody } from '@app/core/generated'
import { useEngineSettings } from './useEngineSettings'
import { useSetup } from './useSetup'
import type { DownloadItem } from '@app/core/types'

export interface CudaEngine {
  status: EnginesBody['cuda']
  /** A llama-server.exe of the user's own is set (engine path not null). */
  custom: boolean
  /** Models run on CUDA now: core's inUse is 'cuda'. */
  inUse: boolean
  /** The engine-cuda download while queued, downloading, verifying, paused or failed. */
  item: DownloadItem | undefined
  /** Whole percent of item (floor of bytes / total × 100; 0 when total is 0); null without an item. */
  progress: number | null
  /** Size of the CUDA download; 0 = no CUDA pin, or core not answered yet. */
  bytes: number
  /** core's fallback sentence, or null. */
  fallback: string | null
}

/**
 * What the GPU card shows about the faster engine. core decides what actually runs; this only asks it what is
 * installed (the event stream asks again when the download finishes) and reads the queue.
 */
export function useCudaEngine(): CudaEngine {
  const { downloads } = useSetup()
  const { path } = useEngineSettings().value
  // Without an answer the engine counts as not installed.
  const engines = useGetEnginesQuery().data
  const status = engines?.cuda ?? 'none'

  const item = downloads.find((candidate) => candidate.id === 'engine-cuda' && candidate.state !== 'done')
  const custom = path !== null
  return {
    status,
    custom,
    inUse: engines?.inUse === 'cuda',
    item,
    progress: item ? (item.total > 0 ? Math.floor((item.bytes / item.total) * 100) : 0) : null,
    bytes: engines?.cudaBytes ?? 0,
    fallback: engines?.fallback ?? null
  }
}
