// llama-server arguments typed as one line, the way llama-swap's config writes them. No shell ever sees the text:
// splitArgs turns it into an argument list that is handed straight to the process. Shared so the settings schema
// (main) and the form (renderer) accept exactly the same text.

/**
 * Every flag core sets itself plus every llama-server flag that reads or writes a file, serves files, downloads, or
 * opens a network address (a denylist, not an allow-list). The forms that only turn a feature off (--no-ui,
 * --no-webui, -no-ag, --no-agent, --no-slots, --no-ui-mcp-proxy, --no-webui-mcp-proxy) stay allowed. core/internal/
 * config keeps the same list, and testdata/reserved.json is what both are tested against. The size and placement
 * flags are core's since it picks them per model (options.context and options.placement).
 */
export const reservedFlags = [
  '-m',
  '--model',
  '--host',
  '--port',
  '--embedding',
  '--embeddings',
  '-mm',
  '--mmproj',
  '-c',
  '--ctx-size',
  '-ngl',
  '--gpu-layers',
  '--n-gpu-layers',
  '-cmoe',
  '--cpu-moe',
  '-ncmoe',
  '--n-cpu-moe',
  '-fit',
  '--fit',
  '-lv',
  '--verbosity',
  '--log-verbosity',
  '--log-file',
  '--log-prompts-dir',
  '--path',
  '--api-prefix',
  '-md',
  '--model-draft',
  '--spec-draft-model',
  '--ple',
  '--shard',
  '-mu',
  '--model-url',
  '-mmu',
  '--mmproj-url',
  '-dr',
  '--docker-repo',
  '-hf',
  '-hfr',
  '--hf-repo',
  '-hff',
  '--hf-file',
  '-hft',
  '--hf-token',
  '-hfd',
  '-hfrd',
  '--hf-repo-draft',
  '--spec-draft-hf',
  '--embd-gemma-default',
  '--fim-qwen-1.5b-default',
  '--fim-qwen-3b-default',
  '--fim-qwen-7b-default',
  '--fim-qwen-7b-spec',
  '--fim-qwen-14b-spec',
  '--fim-qwen-30b-default',
  '--gpt-oss-20b-default',
  '--gpt-oss-120b-default',
  '--vision-gemma-4b-default',
  '--vision-gemma-12b-default',
  '--chat-template-file',
  '--grammar-file',
  '-jf',
  '--json-schema-file',
  '--lora',
  '--lora-scaled',
  '--control-vector',
  '--control-vector-scaled',
  '--control-vector-layer-range',
  '-lcs',
  '--lookup-cache-static',
  '-lcd',
  '--lookup-cache-dynamic',
  '--video-ffmpeg-dir',
  '--models-dir',
  '--models-preset',
  '--slot-save-path',
  '--media-path',
  '--media-allow-private-urls',
  '--rpc',
  '--reuse-port',
  '--connect',
  '--connect-code',
  '--ssl-key-file',
  '--ssl-cert-file',
  '--api-key-file',
  '--ui',
  '--webui',
  '--ui-config',
  '--webui-config',
  '--ui-config-file',
  '--webui-config-file',
  '--ui-mcp-proxy',
  '--webui-mcp-proxy',
  '--ui-mcp-proxy-allow-private-urls',
  '--ui-agent',
  '--mcp-servers-config',
  '--mcp-servers-json',
  '--tools',
  '--tools-runtime',
  '--allow-unauthenticated-tools',
  '-ag',
  '--agent',
  '--props',
  '--metrics',
  '--slots'
]

/** The longest argument text a box may hold. */
export const maxArgsLength = 2000

export type SplitResult = { ok: true; args: string[] } | { ok: false; error: string }

/**
 * Spaces (and tabs, line breaks) separate arguments; "…" keeps spaces inside one. Nothing else is special, so
 * Windows paths keep their backslashes: `--x "D:\My Models\a.gguf"` → ['--x', 'D:\My Models\a.gguf'].
 */
export function splitArgs(text: string, reserved: readonly string[] = reservedFlags): SplitResult {
  if (text.length > maxArgsLength) return { ok: false, error: `At most ${maxArgsLength} characters.` }

  const args: string[] = []
  let current = ''
  let inArg = false // tells "" (an empty argument) apart from nothing at all
  let quoted = false
  for (const char of text) {
    if (char === '"') {
      quoted = !quoted
      inArg = true
    } else if (!quoted && /\s/.test(char)) {
      if (inArg) args.push(current)
      current = ''
      inArg = false
    } else {
      current += char
      inArg = true
    }
  }
  if (quoted) return { ok: false, error: 'A quote " is not closed.' }
  if (inArg) args.push(current)

  // "--port=1" counts as --port too.
  const taken = args.find((arg) => reserved.includes(arg.split('=')[0]))
  if (taken) return { ok: false, error: `${taken.split('=')[0]} is set by OpenVatra and can't be changed.` }
  return { ok: true, args }
}

/**
 * The reverse of splitArgs, for turning an argument list into text: quotes only what needs them. A " inside an
 * argument can't be written in this syntax, so it is dropped.
 */
export function joinArgs(args: string[]): string {
  return args
    .map((arg) => arg.replaceAll('"', ''))
    .map((arg) => (arg === '' || /\s/.test(arg) ? `"${arg}"` : arg))
    .join(' ')
}
