import { readdirSync, readFileSync, writeFileSync } from 'node:fs'
import { extname, join } from 'node:path'
import { gzipSync } from 'node:zlib'
import type { Plugin } from 'vite'

/** The types of file that gzip makes smaller, as the server knows them (server/internal/ui). The fonts are compressed already, and the pages are written anew for each load. */
const TYPES = new Set(['.css', '.js', '.json', '.svg', '.txt'])

/** Smaller files are sent in one packet either way. */
const SMALLEST = 1024

/** Writes a gzipped copy beside each file below dir that is smaller for it, and returns their names. */
export function gzipCopies(dir: string): string[] {
  const made: string[] = []
  for (const name of readdirSync(dir, { recursive: true, encoding: 'utf8' }).sort()) {
    if (!TYPES.has(extname(name))) continue
    const data = readFileSync(join(dir, name))
    if (data.length < SMALLEST) continue
    const gz = gzipSync(data, { level: 9 })
    if (gz.length >= data.length) continue
    writeFileSync(join(dir, name + '.gz'), gz)
    made.push(name + '.gz')
  }
  return made
}

/** Makes the copies once the build has written its files: the server embeds them and compresses nothing for a request (check-29). */
export function gzipped(): Plugin {
  let dir = ''
  return {
    name: '221b-gzip',
    apply: 'build',
    configResolved(c) {
      dir = join(c.root, c.build.outDir)
    },
    closeBundle() {
      gzipCopies(dir)
    },
  }
}
