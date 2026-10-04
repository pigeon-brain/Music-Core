import { spawnSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('../../../', import.meta.url))
const executable = fileURLToPath(new URL('../../node_modules/oxlint/bin/oxlint', import.meta.url))
const result = spawnSync(process.execPath, [
  executable, '-c', 'controller/.oxlintrc.json',
  'controller/src', 'platforms/desktop', ...process.argv.slice(2),
], { cwd: root, stdio: 'inherit' })

if (result.error) throw result.error
process.exit(result.status ?? 1)
