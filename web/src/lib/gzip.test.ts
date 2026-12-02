// @vitest-environment node
import { mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { gunzipSync } from 'node:zlib'
import { afterEach, expect, test } from 'vitest'
import { gzipCopies } from '../../gzip'

let dir = ''
afterEach(() => rmSync(dir, { recursive: true, force: true }))

test('the build gzips the files of the app, and no page, font or tiny file (check-29)', () => {
  dir = mkdtempSync(join(tmpdir(), 'dist-'))
  mkdirSync(join(dir, 'assets'))
  const script = 'export const a = 1\n'.repeat(500)
  writeFileSync(join(dir, 'assets/main-abc.js'), script)
  writeFileSync(join(dir, 'assets/main-abc.css'), '.a { color: red }\n'.repeat(500))
  writeFileSync(join(dir, 'assets/plex.woff2'), 'x'.repeat(5000))
  writeFileSync(join(dir, 'index.html'), '<p></p>'.repeat(500))
  writeFileSync(join(dir, 'favicon.svg'), '<svg/>')
  expect(gzipCopies(dir)).toEqual(['assets/main-abc.css.gz', 'assets/main-abc.js.gz'])
  expect(readdirSync(join(dir, 'assets')).sort()).toEqual(['main-abc.css', 'main-abc.css.gz', 'main-abc.js', 'main-abc.js.gz', 'plex.woff2'])
  const gz = readFileSync(join(dir, 'assets/main-abc.js.gz'))
  expect(gunzipSync(gz).toString()).toBe(script)
  expect(gz.length).toBeLessThan(script.length / 10)
  // The same each time, for a build that can be made again.
  gzipCopies(dir)
  expect(readFileSync(join(dir, 'assets/main-abc.js.gz')).equals(gz)).toBe(true)
})
