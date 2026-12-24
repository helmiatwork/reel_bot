import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'

const load = (name) => JSON.parse(readFileSync(new URL(`./${name}`, import.meta.url), 'utf8'))
const keys = (o, p = '') => Object.entries(o).flatMap(([k, v]) => (v && typeof v === 'object' ? keys(v, `${p}${k}.`) : [`${p}${k}`]))

test('every locale has the same key set as en', () => {
  const en = new Set(keys(load('en.json')))
  for (const file of readdirSync(new URL('.', import.meta.url)).filter((f) => f.endsWith('.json'))) {
    const other = new Set(keys(load(file)))
    assert.deepEqual([...en].filter((k) => !other.has(k)), [], `${file} misses keys`)
    assert.deepEqual([...other].filter((k) => !en.has(k)), [], `${file} has extra keys`)
  }
})

test('every literal $_("key") used by the dashboard pages exists in en', () => {
  const en = new Set(keys(load('en.json')))
  const srcDir = new URL('../', import.meta.url)
  const files = ['App.svelte', ...readdirSync(new URL('pages/', srcDir)).map((f) => `pages/${f}`), ...readdirSync(new URL('lib/', srcDir)).map((f) => `lib/${f}`)]
  const missing = []
  for (const f of files.filter((f) => /\.(svelte|js)$/.test(f))) {
    const text = readFileSync(new URL(f, srcDir), 'utf8')
    // A literal key ends right after its quote; `$_('a.st_' + x)` builds the key at runtime and is skipped.
    for (const m of text.matchAll(/\$_\('([a-z_.]+)'\s*[,)]/g)) if (!en.has(m[1])) missing.push(`${f}: ${m[1]}`)
  }
  assert.deepEqual(missing, [])
})
