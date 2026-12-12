import { mkdir, readFile, writeFile } from 'fs/promises'
import { join } from 'path'
import { _electron as electron, expect, test, type ElectronApplication } from '@playwright/test'
import { appArgs, createUserDataDir, removeUserDataDir, waitForCore } from './testProfile'

let app: ElectronApplication
let userDataDir: string

type Variant = { size: number; runtime: { size: number } }
type Manifest = { tag: string; cuda: { variants: Variant[] } }

test.afterAll(async () => {
  await app?.close()
  await removeUserDataDir(userDataDir)
})

test("core reads the CUDA build from the test profile's own engines folder", async () => {
  const manifest = JSON.parse(await readFile(join('resources', 'llama', 'llama.json'), 'utf8')) as Manifest
  userDataDir = await createUserDataDir()
  // On a PC without this build in the real engines folder, core would answer "none" if it looked there.
  const pinned = join(userDataDir, 'engines', `${manifest.tag}-cuda`)
  await mkdir(pinned, { recursive: true })
  await writeFile(join(pinned, 'llama-server.exe'), '')

  app = await electron.launch({ args: appArgs(userDataDir) })
  const { port, token } = await waitForCore(userDataDir)
  const res = await fetch(`http://127.0.0.1:${port}/api/engines`, {
    headers: { Authorization: `Bearer ${token}` }
  })

  expect(res.ok).toBe(true)
  const body = (await res.json()) as { cuda: string; cudaBytes: number }
  expect(body.cuda).toBe('ready')
  // The PC's driver decides which variant is offered.
  expect(manifest.cuda.variants.map((v) => v.size + v.runtime.size)).toContain(body.cudaBytes)
})
