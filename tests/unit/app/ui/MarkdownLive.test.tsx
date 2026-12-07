import { render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { Markdown } from '@app/ui/Markdown'

vi.mock('@app/ui/expandableMeasure', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@app/ui/expandableMeasure')>()),
  measureLines: vi.fn(() => 20)
}))

const seen = vi.hoisted(() => ({ children: [] as string[] }))

vi.mock('react-markdown', async (importOriginal) => {
  const real = await importOriginal<typeof import('react-markdown')>()
  const Real = real.default
  return {
    ...real,
    default: (props: React.ComponentProps<typeof Real>) => {
      seen.children.push(String(props.children))
      return Real(props)
    }
  }
})

describe('Markdown live', () => {
  it('re-renders only the last chunk when the text grows', () => {
    const { rerender } = render(<Markdown live text={'one\n\ntwo\n\nthree\n'} />)
    seen.children.length = 0

    rerender(<Markdown live text={'one\n\ntwo\n\nthree\nmore'} />)

    expect(seen.children).toEqual(['three\nmore'])
  })

  it('links the [1] of a streaming answer to its source', () => {
    render(
      <Markdown live text={'see [1]'} citations={[{ n: 1, url: 'https://one.example', title: 'One' }]} />
    )

    expect(screen.getByRole('link', { name: 'Source 1: One' })).toHaveAttribute('href', 'https://one.example')
  })

  it('parses a finished answer once, even when it mounts again', () => {
    seen.children.length = 0
    render(<Markdown text="Reopened answer" />).unmount()
    render(<Markdown text="Reopened answer" />)

    expect(seen.children).toEqual(['Reopened answer'])
  })

  it('shows a live math block as text until its closing $$ arrives', () => {
    const { rerender } = render(<Markdown live text={'$$\nx = 1'} />)
    expect(screen.queryByRole('math')).toBeNull()

    rerender(<Markdown live text={'$$\nx = 1\n$$\n'} />)

    expect(screen.getAllByRole('math')).toHaveLength(1)
  })

  it('shows a live answer closed code block whole', () => {
    render(<Markdown live text={'```ts\nconst a = 1\n```\n\nmore'} />)

    expect(screen.getByRole('button', { name: 'Copy code' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Expand' })).toBeNull()
  })
})
