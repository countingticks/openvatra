import {
  createContext,
  memo,
  useContext,
  useMemo,
  useRef,
  type ComponentProps,
  type ReactElement,
  type ReactNode
} from 'react'
import ReactMarkdown, { type Components, type Options } from 'react-markdown'
import rehypeHighlight from 'rehype-highlight'
import rehypeKatex, { type Options as RehypeKatexOptions } from 'rehype-katex'
import remarkGfm from 'remark-gfm'
import remarkMath from 'remark-math'
import 'katex/dist/katex.min.css'
import { CopyButton } from '@app/ui/CopyButton'
import { Expandable } from '@app/ui/Expandable'
import { normalizeMath } from '@app/ui/normalizeMath'
import { isWebUrl } from '@app/ui/webUrl'
import { endsInOpenFence, splitLive } from '@app/ui/splitLive'

/** Language name from the `language-xyz` class that react-markdown puts on a fenced block's <code>. */
function languageOf(children: ReactNode): string {
  const code = children as ReactElement<{ className?: string }> | undefined
  return /language-([\w-]+)/.exec(code?.props?.className ?? '')?.[1] ?? 'text'
}

// False while an answer streams: a growing block is shown whole and collapses once the answer is finished.
const CollapsibleBlocks = createContext(true)

// The pages an answer's search found, or null when it didn't search. Read at render time, so an answer parsed once
// (cached by its text) still follows the sources it has now.
const AllowedLinks = createContext<ReadonlySet<string> | null>(null)

/** An address as compared against the sources: the fragment and a trailing slash don't make it another page. */
function pageKey(url: string): string {
  try {
    const page = new URL(url)
    page.hash = ''
    return page.href.replace(/\/$/, '')
  } catch {
    return url
  }
}

/** A link the model wrote: only http(s) opens, and in an answer that searched only the pages the search found. */
function ModelLink({ href, children }: { href: string | undefined; children: ReactNode }): React.JSX.Element {
  const allowed = useContext(AllowedLinks)
  if (!isWebUrl(href) || (allowed !== null && !allowed.has(pageKey(href)))) return <span>{children}</span>
  return (
    // target=_blank is what makes main's window-open handler send it to the default browser.
    <a href={href} target="_blank" rel="noreferrer" className={linkClass}>
      {children}
    </a>
  )
}

function CodeBlock({ children }: ComponentProps<'pre'>): React.JSX.Element {
  const pre = useRef<HTMLPreElement>(null)
  const collapsible = useContext(CollapsibleBlocks)
  const code = (
    <pre
      ref={pre}
      // Collapsed, the box scrolls both ways: the pre takes its content's width so its own x-scroll stays unused.
      className="overflow-x-auto p-3 font-mono text-[13px] leading-relaxed in-data-[state=collapsed]:w-max in-data-[state=collapsed]:min-w-full"
    >
      {children}
    </pre>
  )
  return (
    <div className="my-3 overflow-hidden rounded-lg border bg-code-block">
      <div className="flex items-center justify-between border-b px-3 py-1 font-sans text-xs text-muted-foreground">
        <span>{languageOf(children)}</span>
        {/* Read the text from the DOM: the highlighted code is many nested spans, the DOM already joins them. */}
        <CopyButton text={() => pre.current?.textContent ?? ''} label="Copy code" />
      </div>
      {collapsible ? (
        <Expandable
          collapseOver={15}
          showLines={12}
          fade="var(--code-block)"
          className="font-mono text-[13px] leading-relaxed"
        >
          {code}
        </Expandable>
      ) : (
        code
      )}
    </div>
  )
}

const linkClass = 'text-primary underline underline-offset-2'

const components: Components = {
  pre: CodeBlock,
  // Inline code only: fenced blocks get their <code> styling from CodeBlock's <pre>.
  code: ({ className, children }) =>
    className ? (
      <code className={className}>{children}</code>
    ) : (
      <code className="rounded bg-muted px-1 py-0.5 font-mono text-[0.9em]">{children}</code>
    ),
  a: ({ href, children }) => <ModelLink href={href}>{children}</ModelLink>,
  // Remote images are never loaded (CSP, and a tracking-pixel risk): show a link to them instead.
  img: ({ src, alt }) => {
    const url = typeof src === 'string' ? src : undefined
    return isWebUrl(url) ? <ModelLink href={url}>{alt || url}</ModelLink> : <span>{alt || url}</span>
  },
  p: ({ children }) => <p className="my-3 first:mt-0 last:mb-0">{children}</p>,
  h1: ({ children }) => <h1 className="mt-5 mb-2 text-xl font-semibold">{children}</h1>,
  h2: ({ children }) => <h2 className="mt-5 mb-2 text-lg font-semibold">{children}</h2>,
  h3: ({ children }) => <h3 className="mt-4 mb-1 font-semibold">{children}</h3>,
  h4: ({ children }) => <h4 className="mt-4 mb-1 font-semibold">{children}</h4>,
  ul: ({ children }) => <ul className="my-3 list-disc pl-6">{children}</ul>,
  ol: ({ children }) => <ol className="my-3 list-decimal pl-6">{children}</ol>,
  li: ({ children }) => <li className="my-1">{children}</li>,
  blockquote: ({ children }) => (
    <blockquote className="my-3 border-l-2 pl-3 text-muted-foreground">{children}</blockquote>
  ),
  hr: () => <hr className="my-5" />,
  table: ({ children }) => (
    <div className="my-3 overflow-x-auto">
      <table className="w-full border-collapse text-left">{children}</table>
    </div>
  ),
  th: ({ children }) => <th className="border-b px-3 py-1.5 font-semibold">{children}</th>,
  td: ({ children }) => <td className="border-b px-3 py-1.5">{children}</td>
}

// Module-level so the arrays aren't new objects on every streamed word.
// normalizeMath leaves only `$$…$$` as math, so remark-math's single-dollar form stays off (prices are text).
const remarkPlugins: NonNullable<Options['remarkPlugins']> = [
  remarkGfm,
  [remarkMath, { singleDollarTextMath: false }]
]
// rehype-katex never throws on bad TeX (its own default). trust: false keeps \href, \url and \includegraphics from making links or images out of model text.
const katexOptions: RehypeKatexOptions = {
  strict: 'ignore',
  trust: false,
  maxExpand: 1000
}
// Raw HTML is deliberately not enabled (no rehype-raw): react-markdown then shows `<script>` as plain text.
// KaTeX goes first, so highlight never sees `language-math` code.
const rehypePlugins: NonNullable<Options['rehypePlugins']> = [[rehypeKatex, katexOptions], rehypeHighlight]
// Stable identity so a memoized chunk with an open fence still skips re-renders.
const mathOnly: NonNullable<Options['rehypePlugins']> = [[rehypeKatex, katexOptions]]

// The parsed output of recent finished answers. Parsing a long answer takes hundreds of milliseconds; the output is
// a pure function of the text (plugins and components never change), so reopening a chat reuses it.
const parsedLimit = 32
const parsed = new Map<string, ReactElement>()

function parsedAnswer(text: string): ReactElement {
  const hit = parsed.get(text)
  if (hit) {
    // Most recently used goes last, so the oldest is first to go.
    parsed.delete(text)
    parsed.set(text, hit)
    return hit
  }
  // react-markdown's sync Markdown is a plain function (no hooks), so its element tree can be kept and reused.
  const element = ReactMarkdown({ children: normalizeMath(text), remarkPlugins, rehypePlugins, components })
  parsed.set(text, element)
  if (parsed.size > parsedLimit) parsed.delete(parsed.keys().next().value as string)
  return element
}

/** One live chunk: finished chunks keep their props, so memo skips them. */
const Chunk = memo(function Chunk({
  text,
  highlight
}: {
  text: string
  highlight: boolean
}): React.JSX.Element {
  return (
    <ReactMarkdown
      remarkPlugins={remarkPlugins}
      rehypePlugins={highlight ? rehypePlugins : mathOnly}
      components={components}
    >
      {normalizeMath(text)}
    </ReactMarkdown>
  )
})

/**
 * Renders an answer's markdown. Untrusted model text in, safe React elements out; typography is the caller's.
 * `live` is for a growing answer: it is cut at safe breaks so only the last chunk re-parses, and a code fence
 * is highlighted once it closes.
 */
// Memoized: a finished answer re-parses only when its text changes, not when the chat around it re-renders.
export const Markdown = memo(function Markdown({
  text,
  live = false,
  links
}: {
  text: string
  live?: boolean
  /** Set for an answer that searched: only these addresses stay links, so a made-up one can't be clicked. */
  links?: readonly string[]
}): React.JSX.Element {
  const key = links?.join(' ')
  // Keyed on the joined addresses, not the array, which callers build anew on each render; a URL has no spaces.
  const allowed = useMemo(() => (key === undefined ? null : new Set(key.split(' ').map(pageKey))), [key])
  if (!live) {
    return (
      <AllowedLinks.Provider value={allowed}>
        <div className="break-words">{parsedAnswer(text)}</div>
      </AllowedLinks.Provider>
    )
  }
  const chunks = splitLive(text)
  const last = chunks.length - 1
  return (
    <div className="break-words">
      <AllowedLinks.Provider value={allowed}>
        <CollapsibleBlocks.Provider value={false}>
          {chunks.map((chunk, i) => (
            <Chunk key={i} text={chunk} highlight={!(i === last && endsInOpenFence(chunk))} />
          ))}
        </CollapsibleBlocks.Provider>
      </AllowedLinks.Provider>
    </div>
  )
})
