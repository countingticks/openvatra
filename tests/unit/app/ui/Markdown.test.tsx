import { readFileSync } from 'fs'
import { act, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Markdown } from '@app/ui/Markdown'
import { measureLines } from '@app/ui/expandableMeasure'
import { showHint } from '../../showHint'

vi.mock('@app/ui/expandableMeasure', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@app/ui/expandableMeasure')>()),
  measureLines: vi.fn(() => 0)
}))

describe('Markdown', () => {
  let writeText: ReturnType<typeof vi.fn<(text: string) => Promise<void>>>

  beforeEach(() => {
    writeText = vi.fn<(text: string) => Promise<void>>().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
  })

  afterEach(() => {
    vi.mocked(measureLines).mockReturnValue(0)
    vi.useRealTimers()
  })

  it('renders a GFM table with its header cells', () => {
    render(<Markdown text={'| Name | Size |\n| --- | --- |\n| a | 1 |'} />)

    expect(screen.getByRole('table')).toBeInTheDocument()
    expect(screen.getByRole('columnheader', { name: 'Name' })).toBeInTheDocument()
    expect(screen.getByRole('columnheader', { name: 'Size' })).toBeInTheDocument()
  })

  it('labels a code block with its language and copies its text', async () => {
    vi.useFakeTimers()
    render(<Markdown text={'```ts\nconst a = 1\n```'} />)

    expect(screen.getByText('ts')).toBeInTheDocument()
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Copy code' }))
    })

    expect(writeText).toHaveBeenCalledWith('const a = 1\n')
    expect(screen.getByRole('button', { name: 'Copied' })).toBeInTheDocument()
    act(() => vi.advanceTimersByTime(1500))
    expect(screen.getByRole('button', { name: 'Copy code' })).toBeInTheDocument()
  })

  it('hints the code copy button as Copy', async () => {
    render(<Markdown text={'```ts\nconst a = 1\n```'} />)

    expect(await showHint(screen.getByRole('button', { name: 'Copy code' }))).toHaveTextContent(/^Copy$/)
  })

  it('collapses a long finished code block and still copies all of it', async () => {
    vi.mocked(measureLines).mockReturnValue(20)
    const code = Array.from({ length: 20 }, (_, i) => `const line${i + 1} = ${i + 1}`).join('\n')
    render(<Markdown text={'```ts\n' + code + '\n```'} />)

    expect(screen.getByRole('button', { name: 'Expand' })).toBeInTheDocument()
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Copy code' }))
    })

    expect(writeText).toHaveBeenCalledWith(code + '\n')
  })

  it('shows no Expand on a short code block', () => {
    vi.mocked(measureLines).mockReturnValue(5)
    render(<Markdown text={'```ts\nconst a = 1\n```'} />)

    expect(screen.queryByRole('button', { name: 'Expand' })).toBeNull()
  })

  it('shows a script tag as text and never makes it an element', () => {
    const { container } = render(<Markdown text="<script>alert(1)</script>" />)

    expect(container).toHaveTextContent('<script>alert(1)</script>')
    expect(container.querySelector('script')).toBeNull()
  })

  it('shows raw HTML as literal text', () => {
    const { container } = render(<Markdown text="<b>x</b>" />)

    expect(container).toHaveTextContent('<b>x</b>')
    expect(container.querySelector('b')).toBeNull()
  })

  it('links http(s) to a new window and drops other schemes', () => {
    render(<Markdown text="[site](https://example.com) and [x](javascript:alert(1))" />)

    expect(screen.getByRole('link', { name: 'site' })).toHaveAttribute('target', '_blank')
    expect(screen.queryByRole('link', { name: 'x' })).toBeNull()
    expect(screen.getByText('x')).toBeInTheDocument()
  })

  describe('in an answer that searched', () => {
    const links = ['https://alpha.example/a', 'https://beta.example/']

    it('keeps a link to a page the search found, ignoring a fragment or trailing slash', () => {
      render(
        <Markdown text={'[A](https://alpha.example/a#top) and [B](https://beta.example)'} links={links} />
      )

      expect(screen.getByRole('link', { name: 'A' })).toHaveAttribute('href', 'https://alpha.example/a#top')
      expect(screen.getByRole('link', { name: 'B' })).toHaveAttribute('href', 'https://beta.example')
    })

    it('shows a link to any other page as plain text, bare addresses included', () => {
      render(
        <Markdown text={'[made up](https://made-up.example/x) and https://other.example/y'} links={links} />
      )

      expect(screen.queryByRole('link')).toBeNull()
      expect(screen.getByText('made up')).toBeInTheDocument()
    })

    it('links nothing when the search found nothing', () => {
      render(<Markdown text="[A](https://alpha.example/a)" links={[]} />)

      expect(screen.queryByRole('link')).toBeNull()
    })

    it('follows new sources for the same text', () => {
      const text = '[A](https://alpha.example/a)'
      render(<Markdown text={text} links={[]} />).unmount()

      render(<Markdown text={text} links={links} />)

      expect(screen.getByRole('link', { name: 'A' })).toBeInTheDocument()
    })

    it('applies to a live answer too', () => {
      render(<Markdown text={'[A](https://alpha.example/a) [X](https://x.example)'} live links={links} />)

      expect(screen.getAllByRole('link').map((link) => link.textContent)).toEqual(['A'])
    })
  })

  it('renders inline math with its TeX annotation', () => {
    render(<Markdown text="Energy: $E = mc^2$" />)

    const math = screen.getByRole('math')
    // jest-dom's matchers only accept HTML and SVG elements, so MathML is read by property.
    expect(math.textContent).toContain('E = mc^2')
    expect(math.getAttribute('display')).not.toBe('block')
  })

  it('renders a formula alone on its lines as a block', () => {
    render(<Markdown text={'\\[ \\int_0^1 x\\,dx \\]'} />)

    expect(screen.getByRole('math').getAttribute('display')).toBe('block')
  })

  it('keeps prices as text', () => {
    render(<Markdown text="between $5 and $10" />)

    expect(screen.queryByRole('math')).toBeNull()
    expect(screen.getByText('between $5 and $10')).toBeInTheDocument()
  })

  it('does not read math inside inline code', () => {
    render(<Markdown text="`$x$`" />)

    expect(screen.queryByRole('math')).toBeNull()
    expect(screen.getByText('$x$')).toBeInTheDocument()
  })

  it('shows invalid TeX in place and keeps rendering the rest', () => {
    render(<Markdown text={'$\\frac{1$ and the rest'} />)

    expect(screen.getByText(/and the rest/)).toBeInTheDocument()
  })

  it('makes no link from TeX', () => {
    render(<Markdown text={'$\\href{https://example.com}{x}$'} />)

    expect(screen.queryByRole('link')).toBeNull()
  })

  it('shows an image as a link to it, never an img', () => {
    const { container } = render(<Markdown text="![cat](https://example.com/c.png)" />)

    expect(screen.getByRole('link', { name: 'cat' })).toHaveAttribute('href', 'https://example.com/c.png')
    expect(container.querySelector('img')).toBeNull()
  })

  describe('live', () => {
    it('shows an open code fence as plain text, still labelled and copyable', () => {
      render(<Markdown live text={'```ts\nconst a = 1\n'} />)

      expect(screen.getByText('const a = 1')).toBeInTheDocument()
      expect(screen.getByText('ts')).toBeInTheDocument()
      expect(screen.getByRole('button', { name: 'Copy code' })).toBeInTheDocument()
    })

    it('highlights the fence once it is closed', () => {
      render(<Markdown live text={'```ts\nconst a = 1\n```\n'} />)

      expect(screen.queryByText('const a = 1')).toBeNull()
      expect(screen.getByText('const')).toBeInTheDocument()
    })

    it('renders the same HTML as the full render for a finished answer', () => {
      const text = readFileSync('tests/perf/fixtures/answer.md', 'utf8')
      // The Copy button's tooltip trigger carries a generated id that differs between two renders.
      const flat = (html: string): string => html.replace(/>\n</g, '><').replace(/ id="base-ui-[^"]*"/g, '')
      const full = render(<Markdown text={text} />)
      // The finished render wraps each code block in Expandable's two divs; a live one doesn't.
      const fullHtml = flat(full.container.innerHTML).replace(
        /<div id="[^"]*" class="font-mono[^"]*"><div>(<pre[\s\S]*?<\/pre>)<\/div><\/div>/g,
        '$1'
      )
      full.unmount()
      const live = render(<Markdown live text={text} />)

      expect(flat(live.container.innerHTML)).toBe(fullHtml)
    })
  })
})
