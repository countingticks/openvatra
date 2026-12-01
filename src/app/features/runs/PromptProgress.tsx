import { useEffect, useState } from 'react'
import type { LiveAnswer } from './runView'

/** How long a prompt reads before the line shows: a cached or short prompt finishes first and never flashes it. */
const SHOW_AFTER_MS = 1000

/** "Reading context… N%" while the model reads a long prompt. Not announced: it sits in the transcript. */
export function PromptProgress({
  progress
}: {
  progress: NonNullable<LiveAnswer['progress']>
}): React.JSX.Element | null {
  const { processed, total, since } = progress
  const [due, setDue] = useState(() => Date.now() - since >= SHOW_AFTER_MS)
  useEffect(() => {
    if (due) return
    const timer = setTimeout(() => setDue(true), Math.max(0, SHOW_AFTER_MS - (Date.now() - since)))
    return () => clearTimeout(timer)
  }, [due, since])
  if (!due) return null
  const pct = Math.min(100, Math.floor((processed / total) * 100))
  return <p className="text-sm text-muted-foreground">Reading context… {pct}%</p>
}
