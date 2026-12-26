import { createAction } from '@reduxjs/toolkit'
import type { Event, MessageDeltaEvent, ReasoningDeltaEvent } from './generated'

/** One frame of core's event stream; each feature's sync listens for the types it owns. */
export const coreEvent = createAction<Event>('core/event')

export type DeltaEvent = MessageDeltaEvent | ReasoningDeltaEvent

/** Core's log is another one than before, as after a restore: what the window remembers of the old one is void. */
export const logReplaced = createAction('core/logReplaced')

/** The answer deltas read in one chunk of the stream, in order; only `liveSlice` reads them. */
export const liveDeltas = createAction<DeltaEvent[]>('core/liveDeltas')

export function isDeltaEvent(event: Event): event is DeltaEvent {
  return event.type === 'message.delta' || event.type === 'reasoning.delta'
}
