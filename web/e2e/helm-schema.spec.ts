// A chart whose values.schema.json needs a schema from outside the chart
// (owner-30, check-15), in a browser (check-23): 221B reads none, and the
// page says so with the schema's address, where the source is saved and
// where it is compared. The chart comes from a Helm repository this test
// serves, on an address the console may read from (as gitrepo.ts does),
// with the schema beside it, so that reading it would work and be seen.
import { execFileSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { createServer, type Server } from 'node:https'
import type { AddressInfo } from 'node:net'
import { networkInterfaces, tmpdir } from 'node:os'
import { join } from 'node:path'
import { inKind, releaseRows, snapshot } from './cluster'
import { expect, test } from './test'

const SAME = { 'Sec-Fetch-Site': 'same-origin' }
const SHERLOCK = { clusters: {}, model: 'claude-opus-5-5', dailyUSD: 20, monthlyUSD: 200 }
const REPO = 'e2e-schema'

test.skip(inKind, 'the console’s pod cannot reach what this test serves')

let dir = ''
let server: Server
let url = ''
let schema = ''
/** What was asked of the server, in order. */
const asked: string[] = []

test.beforeAll(async ({ request }) => {
  const host = Object.values(networkInterfaces())
    .flatMap((list) => list ?? [])
    .find((a) => a.family === 'IPv4' && !a.internal && !a.address.startsWith('169.254.'))!.address
  dir = mkdtempSync(join(tmpdir(), 'e2e-schema-'))
  const at = (...path: string[]) => join(dir, ...path)
  execFileSync('openssl', ['req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '2', '-subj', '/CN=e2e-schema', '-addext', `subjectAltName=IP:${host}`, '-keyout', at('key.pem'), '-out', at('cert.pem')], { stdio: 'ignore' })
  const printed = execFileSync('openssl', ['x509', '-in', at('cert.pem'), '-noout', '-fingerprint', '-sha256'], { encoding: 'utf8' })
  server = createServer({ key: readFileSync(at('key.pem')), cert: readFileSync(at('cert.pem')) }, (req, res) => {
    asked.push(req.url ?? '')
    if (req.url === '/index.yaml') res.end(`apiVersion: v1\nentries:\n  shop:\n    - apiVersion: v2\n      name: shop\n      version: 1.0.0\n      created: "2026-12-01T00:00:00Z"\n      urls: ["shop-1.0.0.tgz"]\n`)
    else if (req.url === '/shop-1.0.0.tgz') res.end(readFileSync(at('shop-1.0.0.tgz')))
    else if (req.url?.startsWith('/schemas/')) res.end('true')
    else res.writeHead(404).end()
  })
  await new Promise<void>((go) => server.listen(0, host, go))
  url = `https://${host}:${(server.address() as AddressInfo).port}`
  schema = `${url}/schemas/${'a-schema-with-a-long-name-'.repeat(4)}color.json`
  mkdirSync(at('shop', 'templates'), { recursive: true })
  writeFileSync(at('shop', 'Chart.yaml'), 'apiVersion: v2\nname: shop\nversion: 1.0.0\n')
  writeFileSync(at('shop', 'values.yaml'), 'color: blue\n')
  writeFileSync(at('shop', 'values.schema.json'), JSON.stringify({ properties: { color: { $ref: schema } } }))
  writeFileSync(at('shop', 'templates', 'cm.yaml'), 'apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}-cm\n')
  execFileSync('tar', ['-czf', at('shop-1.0.0.tgz'), '-C', dir, 'shop'])

  expect((await request.put('/api/v1/sherlock/config', { data: { ...SHERLOCK, clusters: { local: true } }, headers: SAME })).status()).toBe(200)
  const listed = await request.put(`/api/v1/helm-repositories/${REPO}`, { data: { kind: 'helm', url }, headers: SAME })
  expect(listed.status(), await listed.text()).toBe(200)
  const trusted = await request.post(`/api/v1/helm-repositories/${REPO}/trust`, { data: { sha256: printed.split('=')[1]!.trim().replaceAll(':', '').toLowerCase() }, headers: SAME })
  expect(trusted.status(), await trusted.text()).toBe(200)
})

test.afterAll(async ({ request }) => {
  await request.delete(`/api/v1/helm-repositories/${REPO}`, { headers: SAME })
  await request.put('/api/v1/sherlock/config', { data: SHERLOCK, headers: SAME })
  server?.closeAllConnections()
  server?.close()
  if (dir) rmSync(dir, { recursive: true, force: true })
})

for (const width of [1280, 390])
  test(`a schema from outside the chart is named and not read, where the source is and in its diff, at ${width} px`, async ({ page, request }) => {
    await page.setViewportSize({ width, height: 800 })
    const releases = releaseRows(await snapshot(request, ['helm']))
    const r = releases.find((x) => x.revisions > 1) ?? releases[0]!
    const app = `/api/v1/apps/${r.namespace}/${r.name}`
    const words = `needs the schema at ${schema}, and 221B reads no schema from outside a chart`
    await request.delete(`${app}?record=1`, { headers: SAME })
    const saved = await request.put(app, { data: { source: { kind: 'helm', repository: REPO, chart: 'shop', ref: '1.0.0' } }, headers: SAME })
    expect(saved.status(), await saved.text()).toBe(200)
    try {
      await page.goto(`/#/helm/${r.namespace}/${r.name}`)
      const panel = page.getByTestId('app-panel')
      await expect(panel.getByText(words).first()).toBeVisible()
      // The diff against the source says it, whole, with a way to try again.
      await panel.locator('[data-subtab="history"]').click()
      await panel.getByTestId(`revision-tools-${r.revision}`).click()
      await page.getByTestId('revision-tool-diff').click()
      const dialog = page.getByTestId('diff-dialog')
      await dialog.getByTestId('diff-to').selectOption('source')
      const error = dialog.getByTestId('diff-error')
      await expect(error).toContainText(words)
      await expect(error.getByRole('button', { name: 'Try again' })).toBeVisible()
      await expect(dialog.getByText('Comparing…')).toHaveCount(0)
      // All of it is in view: the long address is broken over lines, not cut or over the edge.
      const text = await error.evaluate((el) => {
        const range = document.createRange()
        range.selectNodeContents(el)
        const box = el.getBoundingClientRect()
        return { inside: [...range.getClientRects()].every((x) => x.left >= box.left - 1 && x.right <= box.right + 1), left: box.left, right: box.right }
      })
      expect(text.inside).toBe(true)
      expect(text.left).toBeGreaterThanOrEqual(0)
      expect(text.right).toBeLessThanOrEqual(width)
      await page.keyboard.press('Escape')
      await expect(dialog).toHaveCount(0)
      expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0)
    } finally {
      await request.delete(`${app}?record=1`, { headers: SAME })
    }
    // The chart was read, and the schema was not.
    expect(asked).toContain('/shop-1.0.0.tgz')
    expect(asked.filter((path) => path.startsWith('/schemas/'))).toEqual([])
  })
