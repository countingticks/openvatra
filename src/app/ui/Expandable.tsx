import { useId, useLayoutEffect, useRef, useState, type CSSProperties } from 'react'
import { ChevronDown, ChevronUp } from 'lucide-react'
import { Button } from '@app/ui/button'
import { collapseTarget, measureLines, scrollParent } from '@app/ui/expandableMeasure'
import { cn } from '@app/lib/utils'

/**
 * Clips content longer than `collapseOver` lines to a box of `showLines` lines that scrolls on its own (both ways), behind an
 * Expand button. The fade is sticky so it stays at the bottom of the visible part while the box scrolls. The caller sets
 * the font size and line height on `className`: the line counts are in that unit. A remount starts collapsed.
 */
export function Expandable({
  collapseOver,
  showLines,
  fade,
  className,
  children
}: {
  collapseOver: number
  showLines: number
  fade: string
  className?: string
  children: React.ReactNode
}): React.JSX.Element {
  const id = useId()
  const region = useRef<HTMLDivElement>(null)
  const content = useRef<HTMLDivElement>(null)
  const button = useRef<HTMLButtonElement>(null)
  const [lines, setLines] = useState(0)
  const [open, setOpen] = useState(false)
  // Set by a collapse click: where the button must be after the re-render.
  const keep = useRef<{ parent: HTMLElement; target: number } | null>(null)

  useLayoutEffect(() => {
    const el = content.current
    if (!el) return
    const measure = (): void => setLines(measureLines(el))
    measure()
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    return () => observer.disconnect()
  }, [])

  useLayoutEffect(() => {
    const pending = keep.current
    keep.current = null
    if (!pending || !button.current) return
    pending.parent.scrollTop += button.current.getBoundingClientRect().top - pending.target
  }, [open])

  const over = lines > collapseOver
  const collapsed = over && !open

  const toggle = (): void => {
    const reg = region.current
    const btn = button.current
    if (open && reg && btn) {
      const parent = scrollParent(reg)
      if (parent) {
        const regionBox = reg.getBoundingClientRect()
        const lineHeight = parseFloat(getComputedStyle(reg).lineHeight)
        const collapsedHeight = Number.isFinite(lineHeight) ? showLines * lineHeight : regionBox.height
        keep.current = {
          parent,
          target: collapseTarget({
            visibleTop: parent.getBoundingClientRect().top,
            cutTop: regionBox.top + collapsedHeight,
            buttonTop: btn.getBoundingClientRect().top,
            removed: Math.max(regionBox.height - collapsedHeight, 0)
          })
        }
      }
    }
    setOpen(!open)
  }

  return (
    <>
      <div
        id={id}
        ref={region}
        data-state={over ? (open ? 'open' : 'collapsed') : undefined}
        style={collapsed ? ({ '--lines': showLines, '--fade': fade } as CSSProperties) : undefined}
        className={cn(
          className,
          collapsed &&
            "max-h-[calc(var(--lines)*1lh)] overflow-auto after:pointer-events-none after:sticky after:bottom-0 after:left-0 after:block after:h-[2lh] after:bg-gradient-to-b after:from-transparent after:to-(--fade) after:content-['']"
        )}
      >
        <div ref={content}>{children}</div>
      </div>
      {over && (
        <Button
          ref={button}
          variant="ghost"
          size="xs"
          className="select-none text-muted-foreground hover:bg-transparent hover:text-foreground aria-expanded:bg-transparent aria-expanded:text-muted-foreground aria-expanded:hover:text-foreground dark:hover:bg-transparent"
          aria-expanded={open}
          aria-controls={id}
          onClick={toggle}
        >
          {open ? 'Collapse' : 'Expand'}
          {open ? <ChevronUp aria-hidden /> : <ChevronDown aria-hidden />}
        </Button>
      )}
    </>
  )
}
