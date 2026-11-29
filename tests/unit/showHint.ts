import { fireEvent, waitFor } from '@testing-library/react'

/** Hover a trigger the way a pointer does and wait for its tooltip (the open delay is real time). */
export async function showHint(trigger: HTMLElement): Promise<HTMLElement> {
  hoverTrigger(trigger)
  return waitFor(
    () => {
      const hint = hintShown()
      if (!hint) throw new Error('no hint shown')
      return hint
    },
    { timeout: 2000 }
  )
}

export function hoverTrigger(trigger: HTMLElement): void {
  fireEvent.pointerEnter(trigger)
  fireEvent.mouseEnter(trigger)
  fireEvent.mouseMove(trigger)
}

export function hintShown(): HTMLElement | null {
  return document.querySelector<HTMLElement>('[data-hint]')
}
