# AGENTS.md

Guidance for AI coding agents and human contributors working in this repository.

## Project

OpenVatra is an open-source Windows desktop app that brings local AI tools into one window: Chat, Code and
Automations tabs. It runs everything on the user's own PC. Nothing is hosted.

It is built from these parts; only core and llama-server listen, both on `127.0.0.1` only:

| Part                     | Role                                                                                                                                                                      |
| ------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| core (`core.exe`, Go)    | The local program the window talks to: chats, models, downloads, web search, the HTTP API and, opt-in, a local OpenAI API; keeps running when the window closes           |
| llama-server (llama.cpp) | Runs the GGUF models; core keeps at most one chat model and one embedding model loaded (pinned build in `resources/llama/llama.json`, Vulkan by default, CUDA optional)   |
| Tesseract                | Reads the text of scanned pages: core starts one hidden process per page; Windows' own recognition is the fallback (pinned build in `resources/tesseract/tesseract.json`) |
| SQLite (`openvatra.db`)  | Core's store in its data folder: chats, model settings and fit measurements                                                                                               |
| Hugging Face             | Model search and downloads over HTTPS                                                                                                                                     |
| Search providers         | Web search in chats: DuckDuckGo by default; Brave, Serper (Google) and Tavily with a key; a SearXNG the user runs                                                         |

**Status:** early development; the shell, Chat and model management work (see README), Code and Automations are
placeholders.
Core keeps running when the window closes or the shell restarts; Quit stops it.
Settings: `%APPDATA%\OpenVatra\settings.json` (validated, typed IPC); log: `%APPDATA%\OpenVatra\logs\main.log`.
Model settings live in core (`openvatra.db`), as the sections `engine.llamaserver` and `provider.llamacpp`, each
owned by its package (`core/internal/engine/llamaserver`, `core/internal/provider/llamacpp`).

## Stack

Electron · React 19 · TypeScript (strict) · Redux Toolkit + RTK Query · zod · Tailwind CSS + shadcn/ui · Base UI · lucide-react ·
Fontsource (Geist, Geist Mono, Source Serif 4; bundled, never loaded from the web) · pdfjs-dist (PDF text and pages, in the renderer) · react-markdown + remark-gfm/remark-math + rehype-katex/rehype-highlight (KaTeX) ·
electron-vite · electron-builder · electron-log · Vitest + React Testing Library · Playwright (Electron) · GitHub Actions ·
Go (standard library plus `golang.org/x/sys`, `golang.org/x/net/html` and the SQLite driver `modernc.org/sqlite`) for `core/`, the local program that will own the services.
Do not add dependencies outside this list without asking.

## Commands

```
npm ci               # install exact dependencies from package-lock.json (Node 26, see .nvmrc)
npm run dev          # run the app (builds core and fetches llama.cpp and Tesseract first); the UI hot-reloads,
                     # main/preload changes restart Electron
npm start            # run the last production build (electron-vite preview)
npm run typecheck    # TypeScript checks for main/preload (tsconfig.node) and renderer (tsconfig.web)
npm run lint         # ESLint incl. accessibility rules; zero warnings allowed
npm run format       # format everything with Prettier (format:check only verifies)
npm test             # unit and component tests (Vitest)
npm run check        # format check, typecheck, lint, unit tests, gofmt/go vet/go test; prints only failures
                     # (-- <paths> limits the JS tests; -- --e2e also builds and runs the e2e tests)
npm run inspect      # print element boxes in the built app as text: npm run inspect -- "<selector>" [--shot]
npm run eval:search  # replay recorded web searches (private/eval/search) and print how often the block holds
                     # the answer (-- --record needs a local model and the network)
npm run eval:links   # measure on recorded answers (private/eval/links) how many of their links to a file's passages
                     # are wrong, and the best limits (-- --record needs a local chat and embedding model)
npm run eval:ocr     # measure how much Tesseract and Windows' recognition get wrong on real scans (private/eval/ocr;
                     # -- --draft writes texts to correct, -- --set <dir> another set)
npm run perf         # build unminified, run the perf scenarios (tests/perf), print frame times and load as a table
npm run fetch:llama  # download the pinned llama.cpp build (resources/llama/llama.json) into resources/llama/bin
                     # (dev, build and test:e2e run it)
npm run fetch:tesseract  # download the pinned Tesseract and its languages (resources/tesseract/tesseract.json) into
                     # resources/tesseract; needs 7-Zip (dev, build and test:e2e run it)
npm run build:core   # stop a core running on the default data folder, then go build -C core → resources/core/core.exe
                     # (dev and build run it; needs Go, see core/go.mod)
npm run build        # build core, fetch llama.cpp and Tesseract, typecheck, production build to out/
npm run build:win    # build + Windows installer (electron-builder)
npm run gen:api      # regenerate core/api/openapi.json and src/app/core/generated.ts from core's routes
npm run test:e2e     # build, then launch the real app with Playwright (tests/e2e); full output
                     # (quiet: npm run check -- --e2e, or -- tests/e2e/<name>.spec.ts for some specs)
```

Run `npm run check` before every commit: it covers typecheck, lint, format check and the tests in one short report.

UI components come from shadcn/ui: add them with `npx shadcn@latest add <name>` (config in `components.json`);
they land in `src/app/ui/` and are ours to edit.

## Structure

```
src/main/        Electron main process: windows, tray, settings, starting services, IPC handlers; the main window is a
                 `BaseWindow` with the app as a layer (`WebContentsView`) in it
  browser/       the side panel's web pages: a view for each, their session and what guards both
src/preload/     the only bridge between UI and main; exposes a typed window.api
src/shared/      types shared by main and the UI (IPC contract, settings schema)
src/renderer/    the desktop host: main.tsx and desktopPlatform.ts (the only code that reads window.api)
src/app/         the UI, host-independent; imported as @app/* (and @shared/* for src/shared)
  lib/           small helpers (cn)
  ui/            shadcn components, shared widgets, theme, motion, mascot and assets
  platform/      the Platform type (what the UI needs from its host) and its provider
  core/          generated core client (RTK Query), base query and the event stream
  store/         the Redux store and its slices
  features/<name>/  one folder per feature (models, settings, chat, runs, panel, code, automations), flat, imported only
                 through its index.ts
  shell/         title bar, sidebar, tab routing, dialog host and shortcuts
core/api/        openapi.json, the committed contract of core's HTTP API
core/            Go module (`core.exe`): listens on 127.0.0.1 only, every request needs a per-run token and a
                 matching Host header; bundled into the app as an extra resource, built by `npm run build:core`;
                 started detached by the shell (`core.exe --detach`), found through `data/core.json`;
                 one core per data folder (`data/core.lock`)
core/internal/   engine/ and provider/ are seams with one package per implementation below them;
                 layers_test.go fails when a package imports across its layer; datajob runs the long jobs on the
                 user's data one at a time, backup writes the backup file and restores one, importer makes chats of
                 another app's export
core/cmd/        searcheval, linkseval, ocreval: dev tools behind `npm run eval:search`, `eval:links` and `eval:ocr`;
                 not bundled, CI runs only their tests
core/testdata/   fake-server: a stand-in llama-server the Go tests build
tests/unit/      Vitest + Testing Library in jsdom (config: vitest.config.mts, setup: tests/setup.ts);
                 query by role or label, the way a user finds things — not by class names;
                 tests/unit/app/ mirrors src/app
tests/e2e/       Playwright; each run gets a temporary user-data folder (testProfile.ts), never the real one; it also
                 holds that run's own engines folder
tests/perf/      perf scenarios run by `npm run perf` (Playwright, own config); they measure and print, never assert
resources/llama/ pinned llama.cpp release (llama.json, licence); the Vulkan build is fetched into bin/ (git-ignored)
resources/tesseract/ pinned Tesseract release and languages (tesseract.json, the exe's manifest); fetched into
                 bin/ and tessdata/ (git-ignored)
scripts/         Node helpers behind the npm scripts (check, inspect, perf, build:core, fetch:llama, fetch:tesseract,
                 gen:api, eval:ocr), and the Vite plugin that puts pdf.js's fonts, character maps and image readers under
                 pdfjs/ in the build
```

## Code style

- TypeScript strict; no `any`. Named exports.
- Files `camelCase.ts`; React components `PascalCase.tsx`, one component per file.
- Prettier formatting (2 spaces, single quotes, no semicolons); ESLint must pass.
- The renderer uses no Node APIs; it reaches core over loopback HTTP with a `ui` token, and everything else
  privileged goes through `window.api`, typed in `src/shared/ipc.ts`.
- Keep comments for the _why_; the code should say the _what_.
- App text is not selectable (`globals.css`); text worth copying (messages, errors, paths) opts in with `select-text`.
- Layers, lowest first: `shared → lib/ui → platform/core/store → features → shell/app root → host`. A folder
  imports only layers below it; a feature imports another only as `@app/features/<name>`, along the edges listed in
  `eslint.config.mjs`; cross-folder imports use the alias, never `../`. Lint enforces all of it.

## Security rules

- Every window: `contextIsolation: true`, `nodeIntegration: false`, `sandbox: true`, strict CSP. Its
  `connect-src 'self' http://127.0.0.1:*` is narrowed to core's port by main's request filter; core checks the
  Origin header and answers CORS only for the dev server's origin.
- IPC is answered only for the main frame of the app's own view, compared by object, while it is at the app's URL.
- The window may write to the clipboard (`clipboard-sanitized-write`, from the app's own URL only); every other
  permission, reading the clipboard included, is denied.
- Never load remote web pages inside the app; open external links in the default browser (http/https only). The one
  exception is the side panel's browser (`src/main/browser`): its own session, in memory, or on disk while the user
  keeps cookies (the installed app encrypts them for the Windows user, by the fuse in `electron-builder.yml`), sandboxed,
  no preload, no Node, no permissions, no downloads, http and https only. Every page and frame gets a CSP `sandbox`
  without dialogs; service workers and Chromium's PDF viewer are refused.
- A file such a page's address answers with is loaded again through that session into memory (`browser/webFile.ts`),
  never to disk, and shown by the panel's own views: a PDF by pdf.js, text as text. Everything else is refused.
- That session's only way out is core's relay on `127.0.0.1`, never a direct connection.
- Services listen on `127.0.0.1` only. `core` also requires its token on every request; never log the token.
- Core may open a third listener on `127.0.0.1`, the relay of the side panel's browser, only while main asks for it,
  with a password per start. It reaches public addresses only (never this PC or the networks it is on) and logs nothing.
- core's page fetcher follows the same address rule; a local SearXNG the user set is the one exception. With a search
  proxy the user typed, the proxy dials: core looks each page's name up first and refuses it when any address isn't
  public. Proxies of the environment or of Windows are never used.
- Core reads a user's file again only by id, from the path main registered, while its SHA-256 matches; never from a
  network path. A file opened with _Open file…_ has no SHA-256: its id lasts until core stops.
- Core starts the bundled `tesseract.exe` only for text recognition (`core/internal/ocr`), by its full path, with its own
  fixed arguments; it gets pages that core drew anew, through stdin, and nothing is written to disk or logged.
- Core starts Windows PowerShell only as the fallback of that (`core/internal/ocr`), from the system folder, with its own
  fixed script; page images go through stdin and are never written to disk or logged.
- A model's llama-server arguments can't carry a flag that reads or writes a file, serves files, downloads or opens a
  network address (`config.ReservedFlags`, the same list as `src/shared/args.ts`); a pin bump updates the committed
  `--help` the list is tested against.
- `data/core.json` holds the shell token and is readable by the current user only (protected DACL); never copy
  it elsewhere or log its contents.
- Secrets core stores (search keys) are DPAPI-encrypted for the current user in `data/secrets/`, never logged or
  returned by the API.
- Hugging Face requests may carry the user's token (DPAPI-encrypted in `data/secrets/hf.token`), to Hugging Face
  hosts only; never logged or returned by the API.
- Core may fetch a newer list of suggested models from the repo's `catalog/catalog.json` (`catalog.PublishedURL`)
  and uses it only when its ed25519 signature checks against the key built into core; nothing else from that
  address is used.
- With the `api` section on, core opens a second listener on `127.0.0.1:<port>` for `/v1/models`,
  `/v1/chat/completions` and `/v1/embeddings` only, with its own key (DPAPI-encrypted in `data/secrets/api.key`,
  given only to the shell token); it refuses requests that carry an Origin.
- llama-server writes only where core tells it: each chat's prompt cache (its text as tokens) in
  `%LOCALAPPDATA%\OpenVatra\kv`, deleted with the chat.
- A temporary chat is never listed, indexed or written to the prompt cache; it is deleted when left, when core stops
  and when core starts, and SQLite overwrites what a delete frees (`secure_delete`).
- Core writes a backup, reads one, or reads an import only at a path that main got from Windows' dialog, over a route
  that needs the shell token; the window names only the action, and the path is never logged. A backup holds no secrets
  and isn't encrypted.
- Never commit secrets, tokens, keys, `.env` files or model files.

## Git workflow

- `main` is protected: changes land through pull requests with passing checks.
- Branch names: `feat/<topic>`, `fix/<topic>`, `docs/<topic>`, `chore/<topic>`, `ci/<topic>`.
- CI (`.github/workflows/ci.yml`) runs typecheck, lint and format check, unit tests, the Go checks, and build (incl. `core.exe`) plus e2e tests as four
  parallel Windows jobs (shared setup in `.github/actions/setup`; the `ci` job is the required check) for every
  pull request and push to `main`. Actions are pinned to commit SHAs with the release in a comment.
- Dependency install scripts need approval (`allowScripts` in `package.json`); review any new prompt from
  `npm install-scripts ls` instead of approving everything.
- Commit messages follow [Conventional Commits](https://www.conventionalcommits.org/):
  `type(scope): summary` — types `feat`, `fix`, `docs`, `test`, `refactor`, `chore`, `ci`, `build`;
  scope is the module (`shell`, `services`, `chat`, `code`, `automations`, `setup`).
  Example: `feat(shell): restore last open tab on startup`
- Small, focused commits. Do not mix refactors with features.

## Boundaries

- **Always:** launch the app from tests and scripts with `OPENVATRA_E2E=1` (the Playwright configs and
  `npm run inspect` set it), so nothing appears on the developer's screen or takes their focus; never call `show()`,
  `focus()`, `bringToFront()` or `setOpacity()` there, and skip anything new that pops up (toasts, dialogs) when
  `isE2eRun()`; keep the renderer sandboxed; add or update tests with every behavior change; keep this file
  current when commands or structure change.
- **Ask first:** new dependencies; changes to the security rules; changes to the IPC contract shape.
- **Never:** disable tests to make CI pass; commit secrets or large binaries; push to `main` directly.
