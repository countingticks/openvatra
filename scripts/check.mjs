// Runs the pre-commit checks and prints one line per passing step; only a failing step prints its output.
// Short output keeps the terminal readable and costs an AI agent far fewer tokens than the full logs.
//
//   npm run check                         format check, Go format/vet/tests, the generated client being current
//                                         (contract), typecheck, lint, all unit tests
//   npm run check -- tests/unit/foo       same, but only the unit tests under the given paths
//   npm run check -- --e2e                all of the above, then build the app and run every end-to-end test
//   npm run check -- tests/e2e/a.spec.ts  the checks, then build and run only the given end-to-end specs
/* eslint-disable @typescript-eslint/explicit-function-return-type -- a plain JS script, there is no type syntax to put it in */
import { spawn } from 'node:child_process'

const args = process.argv.slice(2)
const e2ePaths = args.filter((arg) => arg.replaceAll('\\', '/').startsWith('tests/e2e'))
const withE2e = args.includes('--e2e') || e2ePaths.length > 0
const testPaths = args.filter((arg) => arg !== '--e2e' && !e2ePaths.includes(arg))

// Step = [name, command, options]. gofmt -l exits 0 and just lists unformatted files, so any output is a failure.
// None of these depend on each other, so they all run at once: the group takes as long as its slowest step.
const checks = [
  ['format', 'npx prettier --check . --log-level warn'],
  ['typecheck:node', 'npm run typecheck:node --silent'],
  ['typecheck:web', 'npm run typecheck:web --silent'],
  ['lint', 'npm run lint --silent'],
  ['gofmt', 'gofmt -l core', { failsOnOutput: true }],
  ['govet', 'go vet ./...', { cwd: 'core' }],
  ['gotest', 'go test ./...', { cwd: 'core' }],
  ['contract', 'node scripts/genApi.mjs --check'],
  ['test', `npx vitest run --reporter=dot ${testPaths.join(' ')}`.trim()]
]
// Building and launching the app takes minutes, and a broken build fails every test the same way, so these run
// one after the other and only when every check passed.
const e2eSteps = [
  ['build', 'npm run fetch:llama --silent && npm run build:core --silent && npx electron-vite build'],
  ['e2e', `npx playwright test --reporter=dot ${e2ePaths.join(' ')}`.trim()]
]

function run([name, command, options = {}]) {
  const started = Date.now()
  return new Promise((resolve) => {
    const child = spawn(command, {
      shell: true,
      cwd: options.cwd ?? process.cwd(),
      // Tells tests/setup.ts to keep failed-query errors short (see there).
      env: { ...process.env, CHECK_QUIET: '1' }
    })
    let stdout = ''
    let output = ''
    child.stdout.on('data', (chunk) => {
      stdout += chunk
      output += chunk
    })
    child.stderr.on('data', (chunk) => (output += chunk))
    child.on('close', (status) => {
      const seconds = ((Date.now() - started) / 1000).toFixed(1)
      const ok = status === 0 && !(options.failsOnOutput && stdout.trim())
      resolve({ name, command, seconds, ok, output })
    })
  })
}

function report({ name, command, seconds, ok, output }) {
  if (ok) {
    console.log(`ok   ${name} (${seconds}s)`)
    return
  }
  console.log(`FAIL ${name} (${seconds}s): ${command}`)
  // The end of a log holds the summary and the errors; long logs are cut to their last 60 lines.
  console.log(output.trimEnd().split('\n').slice(-60).join('\n'))
}

const started = Date.now()
// Printed in the order above once all are done, so the report reads the same on every run.
const results = await Promise.all(checks.map(run))
results.forEach(report)
let failed = results.some((result) => !result.ok)

if (withE2e) {
  for (const step of e2eSteps) {
    if (failed) {
      console.log(`skip ${step[0]} (an earlier step failed)`)
      continue
    }
    const result = await run(step)
    report(result)
    failed = !result.ok
  }
}

console.log(`${failed ? 'FAIL' : 'ok  '} total (${((Date.now() - started) / 1000).toFixed(1)}s)`)
process.exit(failed ? 1 : 0)
