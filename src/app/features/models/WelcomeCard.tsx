import { useState } from 'react'
import { Ember } from '@app/ui/Ember'
import { DownloadControls } from './DownloadControls'
import { Button } from '@app/ui/button'
import {
  useCancelDownloadMutation,
  useResumeDownloadMutation,
  useStartDownloadMutation
} from '@app/core/generated'
import { useCudaEngine } from './useCudaEngine'
import { useEngineSettings } from './useEngineSettings'
import { useLlamacppSettings } from './useLlamacppSettings'
import { welcomeProgress } from './welcomeProgress'
import { usePlatform } from '@app/platform/usePlatform'
import { useSetup } from './useSetup'
import { failureReason, formatSize } from './modelText'
import { fitText, hardwareLine } from './setupText'

interface WelcomeCardProps {
  /** Opens the Models dialog. */
  onSeeOtherModels: () => void
}

/** Shown in the Chat tab while there are no chat models: one recommendation, one button. */
export function WelcomeCard({ onSeeOtherModels }: WelcomeCardProps): React.JSX.Element | null {
  const { hardware, catalog, downloads } = useSetup()
  const { modelsDir } = useLlamacppSettings().value
  const [problem, setProblem] = useState<string | null>(null)
  const { files } = usePlatform()
  const [startDownload] = useStartDownloadMutation()
  const [cancelDownload] = useCancelDownloadMutation()
  const [resumeDownload] = useResumeDownloadMutation()
  const cuda = useCudaEngine()
  const { build } = useEngineSettings().value

  if (!hardware || !catalog) return null
  const entry = catalog.entries.find((candidate) => candidate.id === catalog.recommended)
  const modelItem = entry && downloads.find((download) => download.id === entry.id)
  const engineItem = downloads.find((download) => download.id === 'engine-cuda')
  // The faster engine comes with the first model, for the one card it is built for.
  const withEngine =
    hardware.gpu?.vendor === 'nvidia' &&
    cuda.status === 'none' &&
    !cuda.custom &&
    build !== 'bundled' &&
    cuda.bytes > 0

  // Rejections carry core's short reason ("not enough space"…); show it instead of failing silently.
  const act = (action: () => Promise<unknown>): void => {
    setProblem(null)
    action().catch((error) => setProblem(failureReason(error)))
  }
  // Main shows the dialog and saves the choice in core; the new folder arrives through core's config.changed.
  const engineActive =
    engineItem?.state === 'queued' ||
    engineItem?.state === 'downloading' ||
    engineItem?.state === 'verifying' ||
    engineItem?.state === 'paused'
  const engineStuck = engineItem?.state === 'paused' || engineItem?.state === 'error'
  const download = (id: string): Promise<unknown> =>
    withEngine
      ? startDownload({ startDownload: { engine: 'cuda' } })
          .unwrap()
          // The engine is a bonus: when it is refused the model still downloads on the bundled one.
          .catch(() => undefined)
          .then(() => startDownload({ startDownload: { catalogId: id } }).unwrap())
      : startDownload({ startDownload: { catalogId: id } }).unwrap()
  const change = (): void => act(async () => files?.pick('modelsDir'))

  return (
    <section
      aria-labelledby="welcome-title"
      className="flex w-full max-w-md flex-col items-center gap-4 rounded-xl border border-border bg-popover p-6 text-center"
    >
      <Ember state="idle" scale={3} />
      <h1 id="welcome-title" className="text-xl font-semibold tracking-tight">
        Let&apos;s get you a model
      </h1>
      <p className="text-sm text-muted-foreground">{hardwareLine(hardware)}</p>

      {entry ? (
        <>
          <div className="flex w-full flex-col gap-1 rounded-lg bg-muted/50 p-3">
            <span className="font-medium">{entry.name}</span>
            <span className="text-sm text-muted-foreground">{entry.summary}</span>
            <span className="text-xs text-muted-foreground">
              {formatSize(entry.sizeBytes)} · {fitText(entry.fit, entry.speed)}
            </span>
          </div>
          <DownloadControls
            item={welcomeProgress(modelItem, engineItem)}
            disabled={entry.diskShortBytes > 0}
            onDownload={() => act(() => download(entry.id))}
            onCancel={() =>
              act(() =>
                Promise.all([
                  cancelDownload({ id: entry.id }).unwrap(),
                  engineActive ? cancelDownload({ id: 'engine-cuda' }).unwrap() : undefined
                ])
              )
            }
            onResume={() =>
              act(() =>
                Promise.all([
                  resumeDownload({ id: entry.id }).unwrap(),
                  engineStuck ? resumeDownload({ id: 'engine-cuda' }).unwrap() : undefined
                ])
              )
            }
          />
          {withEngine && !modelItem && (
            <p className="text-xs text-muted-foreground">
              Includes the faster engine for your NVIDIA card ({formatSize(cuda.bytes)})
            </p>
          )}
          {entry.diskShortBytes > 0 && (
            <p role="alert" className="text-sm text-destructive">
              Not enough free space: about {formatSize(entry.diskShortBytes)} more is needed.
            </p>
          )}
        </>
      ) : (
        <p className="text-sm">
          None of the models we offer will run well on this PC. You can still look at them all and pick one.
        </p>
      )}

      {problem && (
        <p role="alert" className="text-sm text-destructive">
          {problem}
        </p>
      )}

      <p className="text-xs text-muted-foreground">
        Models are saved in {modelsDir ?? 'the OpenVatra\\Models folder in your user folder'}.{' '}
        {files && (
          <Button variant="link" size="xs" className="h-auto p-0 text-xs" onClick={change}>
            Change…
          </Button>
        )}
      </p>
      <Button variant="ghost" size="sm" onClick={onSeeOtherModels}>
        See other models
      </Button>
    </section>
  )
}
