import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('../../../', import.meta.url))
const executable = fileURLToPath(new URL('../../node_modules/oxlint/bin/oxlint', import.meta.url))
mkdirSync(join(root, 'output'), { recursive: true })
const directory = mkdtempSync(join(root, 'output', 'selected-lint-check-'))

function lint(name, source) {
  const path = join(directory, name)
  writeFileSync(path, source)
  const result = spawnSync(process.execPath, [
    executable, '-c', 'controller/.oxlintrc.json', '--no-ignore', '--format', 'json', path,
  ], { cwd: root, encoding: 'utf8' })
  if (result.error) throw result.error
  assert.equal(result.status, 0, result.stderr || result.stdout)
  return JSON.parse(result.stdout).diagnostics
}

try {
  const findings = lint('flagged.ts', `
    const values: number[] = [1, 2, 3];
    values.filter(value => value > 1).map(value => value * 2);
    values.reduce((acc: number[], value) => acc.concat(value), [] as number[]);
    values.reduce((acc: number[], value) => [...acc, value], [] as number[]);
    const asserted = values as unknown as string[];
  `)
  assert.equal(findings.length, 4, JSON.stringify(findings))
  for (const rule of ['no-array-filter-map', 'no-reduce-accumulator-copy', 'no-accumulating-spread', 'no-chained-type-assertions']) {
    assert.ok(findings.some(item => item.code?.endsWith(`(${rule})`) || item.code?.endsWith(`/${rule}`)), JSON.stringify(findings))
  }
  assert.ok(findings.every(item => item.severity === 'warning'))

  const valid = lint('valid.ts', `
    const values: number[] = [1, 2, 3];
    values.reduce((acc: number[], value) => { acc.push(value); return acc }, []);
    const boundary: unknown = JSON.parse('{}');
    if (typeof boundary === 'object' && boundary !== null) console.log(boundary);
    const unrelated = 1;
  `)
  assert.deepEqual(valid, [])
  console.log('Selected lint rules: 4 warnings detected; valid accumulator and boundary checks accepted.')
} finally {
  rmSync(directory, { recursive: true, force: true })
}
