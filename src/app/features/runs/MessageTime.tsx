import { Hint } from '@app/ui/Hint'
import { fullTime, relativeTime } from '@app/ui/relativeTime'
import { useNow } from '@app/ui/useNow'

/** A message's age as <time>, re-rendered each minute; the full date and time in its hint. */
export function MessageTime({ time }: { time: number }): React.JSX.Element {
  const now = useNow()
  return (
    <Hint label={fullTime(time)} describe>
      <time
        dateTime={new Date(time).toISOString()}
        className="mx-1 text-xs text-muted-foreground tabular-nums"
      >
        {relativeTime(time, now)}
      </time>
    </Hint>
  )
}
