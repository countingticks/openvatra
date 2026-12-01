<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset=".github/assets/lockup-horizontal-dark.svg" />
    <img src=".github/assets/lockup-horizontal-light.svg" alt="OpenVatra" width="372" />
  </picture>
</h1>

<p align="center">
  <strong>A private AI workspace for Windows.</strong><br />
  Local models, chat, coding and automation agents in one desktop app. Nothing leaves your PC.
</p>

<p align="center">
  <a href="https://github.com/countingticks/openvatra/actions/workflows/ci.yml"><img src="https://github.com/countingticks/openvatra/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue" alt="MIT license" /></a>
  <img src="https://img.shields.io/badge/platform-Windows%2010%20%7C%2011-0078D4" alt="Windows 10 and 11" />
  <img src="https://img.shields.io/badge/status-early%20development-orange" alt="Early development" />
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset=".github/assets/screenshots/chat-dark.png" />
    <img src=".github/assets/screenshots/chat-light.png" alt="The OpenVatra Chat tab answering with a local model" width="900" />
  </picture>
</p>

## Overview

OpenVatra runs open-weight language models on your own hardware and builds a full workspace around them. It
picks the models that fit your GPU, downloads them, loads them with the right settings and keeps your conversations
in a local database. No account, no cloud service and no telemetry.

_Vatra_ is Romanian for _hearth_, the fire at the centre of a home.

- **Private by design.** Every service binds to `127.0.0.1`. The only network traffic is the model downloads you
  start.
- **Hardware-aware.** Model fit, context size and GPU placement are estimated before a model loads, then replaced
  with measured values once it runs.
- **Always on.** Answers keep streaming after the window closes; the background service stays up until you quit.
- **Open source.** MIT-licensed, with a typed API contract and tests for every behaviour change.

> [!NOTE]
> OpenVatra is in early development and has no installer yet. You can [build it from source](#build-from-source).

## Features

### Chat

<img src=".github/assets/screenshots/context.png" alt="The context popover showing where a chat's tokens go" width="420" align="right" />

- Streaming answers with visible reasoning, Markdown, code blocks and KaTeX math
- Rewind, edit, regenerate or retry any turn
- Quote parts of earlier messages and reply to each quote
- Branch a conversation from any answer; branches nest under their source in the sidebar
- A context meter that shows where the tokens go, with automatic and manual compaction (`/compact`)
- Per-chat answer options and global instructions
- Search across chats, find within a chat (Ctrl+F), rename and export

<br clear="right" />

### Models

<img src=".github/assets/screenshots/models.png" alt="Settings, Get more models: Hugging Face results with a fit line for this PC" width="900" />

- Search Hugging Face for GGUF models, with suggestions that fit this PC
- Each quant shows how well it fits this PC before you download it
- Resumable downloads that survive restarts
- Context size and GPU/CPU placement per model, explained before loading
- CUDA on NVIDIA GPUs, Vulkan everywhere else; mixture-of-experts layers are split automatically
- A live GPU memory bar and the memory each loaded model uses

### Desktop app

<img src=".github/assets/screenshots/palette.png" alt="The Ctrl+K command palette" width="900" />

- Command palette (Ctrl+K) for chats, actions, models and settings
- Custom title bar, collapsible sidebar and keyboard shortcuts throughout
- Light and dark themes, tray mode and start with Windows

### In development

- **Code:** a local coding agent that works on your projects
- **Automations:** an always-on agent that runs recurring tasks

## Architecture

```mermaid
flowchart LR
  subgraph App["OpenVatra (Electron)"]
    UI["UI<br/>React · Redux Toolkit<br/>sandboxed renderer"]
    Main["Main process<br/>windows · tray · settings"]
  end
  Core["core.exe (Go)<br/>runs · chats · model management<br/>SQLite"]
  Llama["llama-server<br/>(llama.cpp)"]
  HF[("Hugging Face")]

  UI -- "HTTP + SSE on 127.0.0.1<br/>per-run token" --> Core
  UI -- "typed IPC" --> Main
  Main -- "starts, watches" --> Core
  Core -- "OpenAI-compatible API" --> Llama
  Core -. "model downloads" .-> HF
```

- **Desktop app.** An Electron shell with a fully sandboxed React renderer. The renderer has no Node access and
  reaches the rest of the system only through a typed IPC bridge and core's HTTP API.
- **core.** A Go service that owns everything long-running: model processes, chat runs, downloads and storage. It
  runs detached, so it outlives the window, and allows one instance per data folder.
- **API contract.** Core's routes generate an OpenAPI document, which in turn generates the UI's typed RTK Query
  client, so a contract change fails the build on both sides.
- **Security.** Core accepts only loopback requests carrying its per-run token and a matching `Host` header. The
  window runs with context isolation, a strict CSP and every browser permission denied except clipboard writes.

## Tech stack

| Area      | Technologies                                                                           |
| --------- | -------------------------------------------------------------------------------------- |
| Desktop   | Electron, electron-vite, electron-builder                                              |
| UI        | React 19, TypeScript (strict), Redux Toolkit + RTK Query, Tailwind CSS, shadcn/ui      |
| Core      | Go (standard library), SQLite (`modernc.org/sqlite`), OpenAPI                          |
| Inference | llama.cpp (CUDA and Vulkan builds)                                                     |
| Quality   | Vitest, React Testing Library, Playwright (Electron), ESLint with a11y rules, Prettier |
| CI        | GitHub Actions on Windows: checks, Go tests, build and end-to-end tests in parallel    |

## Build from source

**Requirements**

- Windows 10 or 11 (64-bit)
- [Node.js 26](https://nodejs.org/) and [Go 1.27](https://go.dev/dl/)
- A GPU with 8 GB+ of VRAM is recommended (NVIDIA for CUDA, any Vulkan-capable GPU otherwise), 16 GB+ of RAM, and
  10–25 GB of disk space per model

**Run**

```powershell
git clone https://github.com/countingticks/openvatra.git
cd openvatra
npm ci
npm run dev
```

`npm run dev` builds core, downloads the pinned llama.cpp release and starts the app with hot reload.

**Other commands**

| Command             | What it does                                                          |
| ------------------- | --------------------------------------------------------------------- |
| `npm run check`     | Format check, typecheck, lint, unit tests and Go checks in one report |
| `npm run test:e2e`  | Build and run the Playwright end-to-end tests against the real app    |
| `npm run build:win` | Production build and Windows installer                                |

Contributor and coding-agent guidelines are in [AGENTS.md](AGENTS.md).

## Data and privacy

Settings, chats and logs stay on your PC, and models live in a folder you choose. Nothing is uploaded. The app connects to the internet only to download llama.cpp and the models you pick.

## Acknowledgements

- [llama.cpp](https://github.com/ggml-org/llama.cpp) runs the models
- [llama-swap](https://github.com/mostlygeek/llama-swap) informed core's model swapping
- [OpenCode](https://github.com/anomalyco/opencode) will power the coding agent

## License

The source code is released under the [MIT License](LICENSE). Third-party components keep their own licenses.

OpenVatra™ is a trademark of countingticks. The name, logo, wordmark and ember mascot are not covered by the MIT
license and are © 2026 countingticks, all rights reserved. You may use them to refer to OpenVatra; forks must use a
different name and their own artwork. See [NOTICE](NOTICE) for the full terms.
