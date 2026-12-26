// What the Data rows show and do: core's job, and the calls to the host that start one.
import { useState } from 'react'
import { coreApi } from '@app/core/coreApi'
import {
  useCancelDataJobMutation,
  useDropStagedRestoreMutation,
  useGetDataQuery,
  useListChatsQuery,
  type DataBody
} from '@app/core/generated'
import { ipcErrorText } from '@app/lib/ipcErrorText'
import { useAppDispatch } from '@app/store/hooks'
import type { DataApi } from '@shared/ipc'

export type DataRow = 'backup' | 'restore' | 'import'

interface DataJob {
  data: DataBody | undefined
  /** Core has no database it can write: nothing here can be done. */
  unavailable: boolean
  /** The sentence of the last call that failed, in its row. */
  failure: { row: DataRow; text: string } | undefined
  start(row: DataRow): void
  cancel(): void
  /** Drops the checked backup. */
  drop(): void
  /** Puts the checked backup in place, or with `undo` the data from before; resolves once core has restarted. */
  apply(action: 'restore' | 'undo'): Promise<void>
}

export function useDataJob(host: DataApi): DataJob {
  const dispatch = useAppDispatch()
  const { data } = useGetDataQuery()
  const chats = useListChatsQuery({})
  const [cancelJob] = useCancelDataJobMutation()
  const [dropStaged] = useDropStagedRestoreMutation()
  const [failure, setFailure] = useState<DataJob['failure']>()
  const { error } = chats
  const unavailable =
    error !== undefined && 'data' in error && (error.data as { error?: string }).error === 'chat_unavailable'

  const fail = (row: DataRow, reason: unknown): void => setFailure({ row, text: ipcErrorText(reason) })

  // The answer is on its way; until then the checked backup must not open its dialog again.
  const forgetStaged = (): void => {
    dispatch(
      coreApi.util.updateQueryData('getData', undefined, (body) => {
        delete body.staged
      })
    )
  }

  function drop(): void {
    forgetStaged()
    dropStaged()
      .unwrap()
      .catch((reason: unknown) => console.error('Could not drop the checked backup', reason))
  }

  return {
    data,
    unavailable,
    failure,
    start(row) {
      setFailure(undefined)
      const call =
        row === 'backup' ? host.backup() : row === 'restore' ? host.chooseRestore() : host.importChats()
      call.catch((reason: unknown) => fail(row, reason))
    },
    cancel() {
      cancelJob()
        .unwrap()
        .catch((reason: unknown) => console.error('Could not cancel', reason))
    },
    drop,
    async apply(action) {
      setFailure(undefined)
      try {
        await (action === 'restore' ? host.confirmRestore() : host.undoRestore())
        if (action === 'restore') forgetStaged()
      } catch (reason) {
        fail('restore', reason)
        if (action === 'restore') drop()
      }
    }
  }
}
