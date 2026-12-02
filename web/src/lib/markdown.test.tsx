import { describe, expect, it } from 'vitest'
import { render } from '@testing-library/react'
import { Markdown, parseBlocks, parseInline } from './markdown'

describe('markdown', () => {
  it('reads paragraphs, lists, code and tables', () => {
    const b = parseBlocks('The cause.\nMore of it.\n\n- one\n- two\n  continued\n\n1. first\n2. second\n\n```sh\nkubectl get pods\n```\n\n| A | B |\n| --- | --- |\n| 1 | 2 |\n')
    expect(b.map((x) => x.t)).toEqual(['p', 'ul', 'ol', 'code', 'table'])
    expect(b[0]).toEqual({ t: 'p', text: 'The cause. More of it.' })
    expect(b[1]).toEqual({ t: 'ul', items: ['one', 'two continued'] })
    expect(b[3]).toEqual({ t: 'code', lang: 'sh', text: 'kubectl get pods', open: false })
    expect(b[4]).toEqual({ t: 'table', head: ['A', 'B'], rows: [['1', '2']] })
  })

  // web-lib#14: steps parted by a blank line or a code block all read "1.".
  it('keeps numbering steps across blank lines and code blocks', () => {
    const b = parseBlocks('1. Check the logs:\n\n```sh\nkubectl logs web\n```\n\n2. Restart it:\n\n```sh\nkubectl rollout restart deploy/web\n```\n')
    expect(b.map((x) => x.t)).toEqual(['ol', 'code', 'ol', 'code'])
    expect(b[0]).toEqual({ t: 'ol', items: ['Check the logs:'], start: 1 })
    expect(b[2]).toEqual({ t: 'ol', items: ['Restart it:'], start: 2 })
    expect(parseBlocks('1. a\n\n2. b\n\n3. c')).toEqual([{ t: 'ol', items: ['a', 'b', 'c'], start: 1 }])
    const { container } = render(<Markdown text={'1. a\n\n```\nx\n```\n\n2. b'} link={() => null} code={(t, _l, _o, k) => <pre key={k}>{t}</pre>} />)
    const lists = container.querySelectorAll('ol')
    expect([...lists].map((o) => o.getAttribute('start'))).toEqual([null, '2'])
  })

  it('reads a link or code inside bold (web-lib-cut-12)', () => {
    const { container } = render(<Markdown text={'**[web/api-0](221b://Pod/web/api-0)** and **`kubectl get pods`**'} link={(url, label) => <a href={url}>{label}</a>} code={() => null} />)
    expect(container.querySelector('strong a')?.getAttribute('href')).toBe('221b://Pod/web/api-0')
    expect(container.querySelector('strong code')?.textContent).toBe('kubectl get pods')
    expect(container.textContent).not.toContain('**')
    expect(container.textContent).not.toContain('`')
  })

  it('reads a fence with an info string after its language (web-lib-cut-14)', () => {
    expect(parseBlocks('```yaml:values.yaml\nreplicas: 2\n```\nDone.')).toEqual([
      { t: 'code', lang: 'yaml', text: 'replicas: 2', open: false },
      { t: 'p', text: 'Done.' },
    ])
    expect(parseBlocks('```sh title="restart"\nkubectl rollout restart deploy/web\n```')).toEqual([{ t: 'code', lang: 'sh', text: 'kubectl rollout restart deploy/web', open: false }])
  })

  it('splits a table row only on its own pipes (web-lib-cut-15)', () => {
    expect(parseBlocks('| Command | What |\n| --- | --- |\n| `kubectl get pods \\| grep web` | finds a \\| b |\n')).toEqual([{ t: 'table', head: ['Command', 'What'], rows: [['`kubectl get pods | grep web`', 'finds a | b']] }])
    expect(parseBlocks('| A | B |\n| --- | --- |\n| `x | y` | z |\n')[0]).toEqual({ t: 'table', head: ['A', 'B'], rows: [['`x | y`', 'z']] })
  })

  it('keeps a nested list under its item (web-lib-cut-13)', () => {
    expect(parseBlocks('1. Check the node:\n   - its conditions\n   - its taints\n2. Drain it')).toEqual([{ t: 'ol', start: 1, items: ['Check the node:', 'Drain it'], subs: [[{ t: 'ul', items: ['its conditions', 'its taints'] }]] }])
    expect(parseBlocks('- a\n  - b\n- c')).toEqual([{ t: 'ul', items: ['a', 'c'], subs: [[{ t: 'ul', items: ['b'] }]] }])
    const { container } = render(<Markdown text={'- a\n  - b\n- c'} link={() => null} code={() => null} />)
    expect(container.querySelectorAll('ul ul li')).toHaveLength(1)
    expect(container.querySelector('ul > li')!.textContent).toBe('ab')
  })

  it('runs an unclosed fence to the end, as an answer arrives', () => {
    expect(parseBlocks('Run:\n\n```\nkubectl drain')).toEqual([
      { t: 'p', text: 'Run:' },
      { t: 'code', lang: '', text: 'kubectl drain', open: true },
    ])
  })

  it('reads code, bold and links inline, and nothing else as markup', () => {
    expect(parseInline('Pod [web/api-0](221b://Pod/web/api-0) is **down**: `CrashLoopBackOff` <script>')).toEqual([
      { t: 'text', text: 'Pod ' },
      { t: 'link', text: 'web/api-0', url: '221b://Pod/web/api-0' },
      { t: 'text', text: ' is ' },
      { t: 'b', text: 'down' },
      { t: 'text', text: ': ' },
      { t: 'code', text: 'CrashLoopBackOff' },
      { t: 'text', text: ' <script>' },
    ])
  })
})
