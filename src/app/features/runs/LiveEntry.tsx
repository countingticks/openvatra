import { useState } from 'react'
import type { RunSnapshot } from '@app/core/generated'
import { useAppSelector } from '@app/store/hooks'
import { AnswerBlock } from './AnswerBlock'
import { PromptProgress } from './PromptProgress'
import { SearchLine } from './SearchLine'
import { SourceList } from './SourceList'
import { searchProgressLine, thoughtLabel } from './answerText'
import { selectSched } from './liveSlice'
import { waitingLine } from './runView'
import { useLiveAnswer } from './useLiveAnswer'

/** The answer a run is writing now; before any of it arrives, why it has not started (when there is a reason). */
export function LiveEntry({
  runId,
  activeRun,
  model,
  modelLoading
}: {
  runId: string
  activeRun: RunSnapshot | null
  model: string
  modelLoading: boolean
}): React.JSX.Element | null {
  const live = useLiveAnswer(runId)
  const sched = useAppSelector(selectSched)
  // Fixed at the first frame with text, so the label stops counting once the model starts answering.
  const [thoughtMs, setThoughtMs] = useState<number | null>(null)
  if (thoughtMs === null && live !== undefined && live.text !== '' && live.reasoningAt !== null) {
    const { reasoningAt } = live
    setThoughtMs(() => Date.now() - reasoningAt)
  }

  if (live === undefined || (live.text === '' && live.reasoning === '')) {
    const line = waitingLine({ activeRun, live, sched, model, modelLoading })
    const searching = live?.search && !live.searched ? searchProgressLine(live.search) : null
    const status =
      line !== null || searching !== null ? (
        <p className="text-sm text-muted-foreground">{line ?? searching}</p>
      ) : live?.progress ? (
        <PromptProgress progress={live.progress} />
      ) : null
    if (live?.searched === undefined) return status
    return (
      <>
        <SearchLine search={live.searched} />
        {status}
      </>
    )
  }
  return (
    <AnswerBlock
      header={live.searched && <SearchLine search={live.searched} />}
      text={live.text}
      live
      reasoning={live.reasoning}
      thinkingLabel={live.text === '' ? 'Thinking…' : thoughtLabel(Math.max(1, thoughtMs ?? 0))}
    >
      {live.searched && live.text !== '' && <SourceList sources={live.searched.sources} />}
    </AnswerBlock>
  )
}
