import type { DownloadItem } from '@app/core/types'

/**
 * The Welcome card's one progress for the model and the engine downloaded before it. undefined until the model
 * is queued.
 */
export function welcomeProgress(
  model: DownloadItem | undefined,
  engine: DownloadItem | undefined
): DownloadItem | undefined {
  if (!model) return undefined
  // A failed engine is left out: the model still works on the bundled one.
  if (!engine || engine.state === 'error') return model

  const engineBytes = engine.state === 'done' ? engine.total : engine.bytes
  // The model waits in the queue while the engine downloads, so the bar shows what is moving.
  const engineLeads =
    model.state === 'queued' && (engine.state === 'downloading' || engine.state === 'verifying')
  return {
    id: model.id,
    name: model.name,
    error: model.error,
    bytes: model.bytes + engineBytes,
    total: model.total + engine.total,
    state: engineLeads ? engine.state : model.state,
    speed: engineLeads ? engine.speed : model.speed
  }
}
