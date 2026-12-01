import { memo, useEffect } from 'react'
import { render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { CommandsProvider, useCommands, useRegisterCommands, type Command } from '@app/ui/commands'

function row(id: string, overrides: Partial<Command> = {}): Command {
  return { id, group: 'actions', label: id, disabled: null, run: () => undefined, ...overrides }
}

function Registrant({ commands }: { commands: readonly Command[] }): null {
  useRegisterCommands(commands)
  return null
}

const Reader = memo(function Reader({ onRender }: { onRender?: () => void }): React.JSX.Element {
  onRender?.()
  const commands = useCommands()
  return (
    <ul aria-label="Rows">
      {commands.map((command) => (
        <li key={`${command.group}:${command.id}`}>
          {command.label}
          {command.disabled ? ` (${command.disabled})` : ''}
        </li>
      ))}
    </ul>
  )
})

const listed = (): string[] => screen.queryAllByRole('listitem').map((item) => item.textContent ?? '')

describe('commands registry', () => {
  it('lists the rows of a mounted component and drops them when it unmounts', () => {
    const { rerender } = render(
      <CommandsProvider>
        <Registrant commands={[row('find'), row('compact')]} />
        <Reader />
      </CommandsProvider>
    )
    expect(listed()).toEqual(['find', 'compact'])

    rerender(
      <CommandsProvider>
        <Reader />
      </CommandsProvider>
    )
    expect(listed()).toEqual([])
  })

  it('lists registrants in mount order', () => {
    const { rerender } = render(
      <CommandsProvider>
        <Registrant commands={[row('first')]} />
        <Reader />
      </CommandsProvider>
    )
    rerender(
      <CommandsProvider>
        <Registrant commands={[row('first')]} />
        <Registrant commands={[row('second-a'), row('second-b')]} />
        <Reader />
      </CommandsProvider>
    )
    expect(listed()).toEqual(['first', 'second-a', 'second-b'])
  })

  it('shows a changed disabled reason', () => {
    const { rerender } = render(
      <CommandsProvider>
        <Registrant commands={[row('compact')]} />
        <Reader />
      </CommandsProvider>
    )
    rerender(
      <CommandsProvider>
        <Registrant commands={[row('compact', { disabled: 'Nothing to summarise yet' })]} />
        <Reader />
      </CommandsProvider>
    )
    expect(listed()).toEqual(['compact (Nothing to summarise yet)'])
  })

  it('does not re-render readers for a new run, and runs the latest one', () => {
    const first = vi.fn()
    const second = vi.fn()
    const onRender = vi.fn()
    const read: { current: readonly Command[] } = { current: [] }
    function Capture(): null {
      const commands = useCommands()
      useEffect(() => {
        read.current = commands
      })
      return null
    }
    const tree = (run: () => void): React.JSX.Element => (
      <CommandsProvider>
        <Registrant commands={[row('find', { run })]} />
        <Reader onRender={onRender} />
        <Capture />
      </CommandsProvider>
    )
    const { rerender } = render(tree(first))
    const rendersBefore = onRender.mock.calls.length

    rerender(tree(second))
    // The reader is memoised, so only a notification from the registry could render it again.
    expect(onRender.mock.calls.length).toBe(rendersBefore)

    read.current[0].run()
    expect(first).not.toHaveBeenCalled()
    expect(second).toHaveBeenCalledOnce()
  })

  it('does nothing without a provider', () => {
    render(
      <>
        <Registrant commands={[row('find')]} />
        <Reader />
      </>
    )
    expect(listed()).toEqual([])
  })
})
