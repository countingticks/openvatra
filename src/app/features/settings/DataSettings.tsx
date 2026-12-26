import { useRef, useState } from 'react'
import type { Job, Staged } from '@app/core/generated'
import { Button } from '@app/ui/button'
import { SettingGroup } from '@app/ui/SettingGroup'
import { SettingRow, type RowMessage } from '@app/ui/SettingRow'
import type { DataApi } from '@shared/ipc'
import {
  cancelledImportText,
  importedText,
  percentOf,
  restoredText,
  sizeProgress,
  stagedText,
  undoText
} from './dataText'
import { RestoreDialog } from './RestoreDialog'
import { useDataJob, type DataRow } from './useDataJob'

const done = (text: string): RowMessage => ({ text, role: 'status', tone: 'default' })
const stopped = (text: string): RowMessage => ({ text, role: 'status' })
const failed = (text: string): RowMessage => ({ text, role: 'alert', tone: 'destructive' })

const replaced =
  'It replaces what is here now, which is kept for 7 days so that you can undo this. Models and keys stay as they are. An answer being written stops.'

const hints: Record<DataRow, string> = {
  backup:
    "Chats, projects, files, prompts and the chat and model settings in one file, without models and keys. The file isn't encrypted.",
  restore: 'Replaces everything here with a backup',
  import: 'From a ChatGPT or Claude export, without pictures'
}

/** What the end of a row's job says; nothing while it runs, or after a restore's check, whose answer is the dialog. */
function ending(job: Job): RowMessage | undefined {
  if (job.state === 'failed') return job.error ? failed(job.error.message) : undefined
  if (job.state === 'cancelled') {
    if (job.kind === 'backup') return stopped('Cancelled.')
    return stopped(
      job.kind === 'restore'
        ? 'Cancelled. Nothing was changed.'
        : cancelledImportText(job.import ?? undefined)
    )
  }
  if (job.state !== 'done') return undefined
  if (job.kind === 'backup') return done('Backup saved.')
  return job.kind === 'import' && job.import ? done(importedText(job.import)) : undefined
}

function running(job: Job): string {
  if (job.kind === 'import') return `Importing… ${percentOf(job.done, job.total)}%`
  return sizeProgress(job.kind === 'backup' ? 'Backing up' : 'Checking the backup', job.done, job.total)
}

const barNames: Record<DataRow, string> = {
  backup: 'Backup progress',
  restore: 'Restore progress',
  import: 'Import progress'
}

function Bar({ job }: { job: Job }): React.JSX.Element {
  const percent = percentOf(job.done, job.total)
  return (
    <div
      role="progressbar"
      aria-label={barNames[job.kind]}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={percent}
      className="mt-2 h-1 w-80 max-w-full overflow-hidden rounded-full bg-border-strong"
    >
      <div
        className="h-full rounded-full bg-foreground transition-[width] duration-250 ease-linear"
        style={{ width: `${percent}%` }}
      />
    </div>
  )
}

/** Backup, restore and import. Core does the work; the host asks Windows where. */
export function DataSettings({ host }: { host: DataApi }): React.JSX.Element {
  const { data, unavailable, failure, start, cancel, drop, apply } = useDataJob(host)
  const [busy, setBusy] = useState(false)
  const [undoing, setUndoing] = useState(false)
  // What the dialog was opened with, kept while it restarts core and while it closes.
  const [shown, setShown] = useState<Staged>()
  const staged = data?.staged ?? undefined
  if (staged && !busy && staged !== shown) setShown(staged)
  const restoreButton = useRef<HTMLButtonElement>(null)
  const undoButton = useRef<HTMLButtonElement>(null)
  const job = data?.job ?? undefined
  const active = job?.state === 'running' ? job : undefined
  const previous = data?.previous ?? undefined

  /** What a row says, and the button that starts or cancels its job. */
  function row(
    kind: DataRow,
    action: string,
    extra?: { message?: RowMessage; before?: React.ReactNode; ref?: React.Ref<HTMLButtonElement> }
  ): React.JSX.Element {
    const mine = active?.kind === kind ? active : undefined
    let hint = hints[kind]
    let message: RowMessage | undefined
    if (unavailable) hint = "Chat storage isn't available."
    else if (mine) hint = running(mine)
    else if (failure?.row === kind) message = failed(failure.text)
    else message = (job?.kind === kind ? ending(job) : undefined) ?? extra?.message
    return (
      <SettingRow
        label={kind === 'backup' ? 'Backup' : kind === 'restore' ? 'Restore' : 'Import chats'}
        hint={hint}
        message={message}
        below={mine && <Bar job={mine} />}
      >
        <div className="flex items-center gap-2">
          {!mine && extra?.before}
          {/* One button, so the focus stays on it when the job starts and ends. */}
          <Button
            ref={extra?.ref}
            variant="outline"
            size="sm"
            disabled={!mine && (unavailable || data === undefined || active !== undefined)}
            onClick={() => (mine ? cancel() : start(kind))}
          >
            {mine ? 'Cancel' : action}
          </Button>
        </div>
      </SettingRow>
    )
  }

  async function confirm(kind: 'restore' | 'undo'): Promise<void> {
    setBusy(true)
    await apply(kind)
    setBusy(false)
    setUndoing(false)
  }

  const asksRestore = !undoing && (busy || staged !== undefined)

  return (
    <SettingGroup title="Data">
      {row('backup', 'Back up…')}
      {row('restore', 'Restore…', {
        ref: restoreButton,
        message:
          data?.lastRestore === 'failed'
            ? failed("The backup couldn't be put in place. Nothing was changed.")
            : previous && done(restoredText(previous)),
        before: previous && (
          <Button
            ref={undoButton}
            variant="outline"
            size="sm"
            disabled={unavailable || active !== undefined}
            onClick={() => setUndoing(true)}
          >
            Undo
          </Button>
        )
      })}
      {row('import', 'Import…')}
      <RestoreDialog
        open={asksRestore}
        title="Restore this backup?"
        paragraphs={shown ? [stagedText(shown), replaced] : []}
        action="Restore"
        doing="Restoring…"
        busy={busy}
        onConfirm={() => void confirm('restore')}
        onCancel={drop}
        finalFocus={() => restoreButton.current}
      />
      <RestoreDialog
        open={undoing}
        title="Undo the restore?"
        paragraphs={previous ? [undoText(previous)] : []}
        action="Undo"
        doing="Undoing…"
        busy={busy}
        onConfirm={() => void confirm('undo')}
        onCancel={() => setUndoing(false)}
        finalFocus={() => undoButton.current ?? restoreButton.current}
      />
    </SettingGroup>
  )
}
