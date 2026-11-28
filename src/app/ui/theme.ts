// Light or dark: main sets the mode (nativeTheme.themeSource, from Settings → Theme), and it reaches the page as
// `prefers-color-scheme`. This mirrors it onto the `dark` class the design tokens key off, live: switching in
// Settings, or Windows switching while Theme is System, restyles the window at once.
const darkQuery = '(prefers-color-scheme: dark)'
const switching = 'data-theme-switching'

/** Starts following the colour scheme; returns a function that stops. */
export function followColorScheme(root: HTMLElement = document.documentElement): () => void {
  const media = window.matchMedia?.(darkQuery)
  let pending: number | undefined
  const toggle = (): void => {
    root.classList.toggle('dark', media?.matches ?? false)
  }
  // Transitions are off for the frames around a live switch, so every colour changes at once, not in a fade.
  const apply = (): void => {
    if (pending !== undefined) cancelAnimationFrame(pending)
    root.setAttribute(switching, '')
    toggle()
    void getComputedStyle(root).color
    pending = requestAnimationFrame(() => {
      pending = requestAnimationFrame(() => {
        pending = undefined
        root.removeAttribute(switching)
      })
    })
  }
  toggle()
  media?.addEventListener('change', apply)
  return () => {
    media?.removeEventListener('change', apply)
    if (pending !== undefined) cancelAnimationFrame(pending)
    root.removeAttribute(switching)
  }
}
