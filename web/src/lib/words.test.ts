// What 221B calls processing capacity: vCPU, everywhere (owner-42).
import { describe, expect, it } from 'vitest'

const files = import.meta.glob<string>('../**/*.{ts,tsx,sh}', { query: '?raw', import: 'default', eager: true })

/** A file without its comments: they are for people who read the code. */
function code(path: string, text: string): string {
  if (path.endsWith('.sh')) return text
  return text.replace(/\/\*[\s\S]*?\*\//g, (c) => c.replace(/[^\n]/g, '')).replace(/(^|\s)\/\/.*$/gm, '$1')
}

describe('the words for processing capacity (owner-42)', () => {
  it('are vCPU: no text of the web app says CPU, threads or cores', () => {
    const found: string[] = []
    let read = 0
    for (const [path, text] of Object.entries(files)) {
      // Tests, and their rows, say what they expect or what Kubernetes says.
      if (/\.test\.tsx?$|\/test\//.test(path)) continue
      read++
      code(path, text)
        .split('\n')
        .forEach((line, i) => {
          // VCPU_LEGEND says what 1 vCPU is, so it names them.
          if (line.includes('export const VCPU_LEGEND')) return
          // A count of a process's threads is no processing capacity: the
          // least move of the leak test on it (MX-62, MX-63), as the
          // server's own words test allows in detect_options.go.
          if (line.includes("id: 'observability.detect_min_threads'")) return
          if (/\b(CPUs?|[Tt]hreads?|[Cc]ores)\b/.test(line)) found.push(`${path}:${i + 1}: ${line.trim()}`)
        })
    }
    expect(read).toBeGreaterThan(200)
    expect(found).toEqual([])
  })
})
