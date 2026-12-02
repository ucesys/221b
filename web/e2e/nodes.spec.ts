// The Nodes tab, as P1-13 to P1-17 describe it.
import { readFileSync } from 'node:fs'
import type { Locator, Page } from '@playwright/test'
import { expect, test } from './test'
import { NODE_COLUMNS, nodeTerms } from '../src/columns/nodes'
import { compareNatural, fMem, fVCPU, pct } from '../src/lib/format'
import { NODE_NAME_MAX, fGB, free, nodeNameWidth, toneRank } from '../src/lib/nodes'
import { defaultHidden, exportTable, matchesQuery, queryWords, visibleColumns } from '../src/lib/table'
import { inKind, kubectl, kubectlYAML, nodeRows, snapshot, stableYAML } from './cluster'
import { readSheet } from './xlsx'

const DEFAULT_HIDDEN = defaultHidden(NODE_COLUMNS)

const shownNames = (page: Page) => page.locator('[data-node]').evaluateAll((els) => els.map((e) => e.getAttribute('data-node') ?? ''))

async function open(page: Page) {
  await page.goto('/#/nodes')
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
}

test.beforeEach(async ({ page }) => {
  await open(page)
})

test('shows the cluster and every node', async ({ page, request }) => {
  const snap = await snapshot(request)
  const rows = nodeRows(snap)
  await expect(page.getByTestId('cluster')).toContainText(snap.cluster!.name)
  await expect(page.getByTestId('cluster-version')).toHaveText(snap.cluster!.version)
  if (inKind) {
    const v = JSON.parse(await kubectl('version', '-o', 'json')) as { serverVersion: { gitVersion: string } }
    expect(snap.cluster!.version).toBe(v.serverVersion.gitVersion)
  }
  await expect(page.locator('[data-node]')).toHaveCount(rows.length)
  const cp = rows.filter((r) => r.role === 'control-plane').length
  const roles = page.getByRole('group', { name: 'Show nodes by role' })
  await expect(roles.getByRole('button', { name: /^All/ })).toContainText(String(rows.length))
  await expect(roles.getByRole('button', { name: /Control plane/ })).toContainText(String(cp))
  await expect(roles.getByRole('button', { name: /Workers/ })).toContainText(String(rows.length - cp))
  // No summary line and no capacity cards: the home page will have them.
  await expect(page.getByRole('heading', { level: 1 })).toHaveCount(0)
  await expect(page.getByTestId('shown')).toHaveText('')
})

test('shows the role, allocatable and free resources of every node', async ({ page, request }) => {
  const snap = await snapshot(request)
  for (const r of nodeRows(snap).slice(0, 3)) {
    const cells = page.locator(`[data-node="${r.name}"] > span`)
    await expect(cells.nth(1)).toHaveText(r.role === 'control-plane' ? 'master' : 'worker')
    // Name, role, status, then the resources (Problems left the table at the Phase 10.1 review).
    // The amounts are in vCPU and GB, as the headings say, the requested ones with their bar and their percentage in its tooltip (owner-26, owner-42).
    await expect(cells.nth(3)).toHaveText(fVCPU(r.cpu.requested))
    expect(await cells.nth(3).locator('.rk-meter').getAttribute('title')).toContain(`vCPU requested ${fVCPU(r.cpu.requested)} of ${fVCPU(r.cpu.allocatable, { unit: true })} (`)
    await expect(cells.nth(4)).toHaveText(fVCPU(r.cpu.allocatable))
    await expect(cells.nth(5)).toHaveText(fVCPU(free(r.cpu)))
    await expect(cells.nth(6)).toHaveText(fGB(r.memory.requested))
    expect(await cells.nth(6).locator('.rk-meter').getAttribute('title')).toContain(`Memory requested ${fGB(r.memory.requested)} of ${fGB(r.memory.allocatable)} GB (`)
    await expect(cells.nth(7)).toHaveText(fGB(r.memory.allocatable))
    await expect(cells.nth(8)).toHaveText(fGB(free(r.memory)))
    // Pods come and go on a real cluster: the figure is the one the server has now.
    await expect
      .poll(async () => {
        const now = nodeRows(await snapshot(request)).find((n) => n.name === r.name)!
        return (await cells.nth(9).textContent()) === `${now.pods.running} / ${now.pods.capacity}`
      })
      .toBe(true)
  }
  // The role is not repeated in the node column: it holds the name alone.
  const first = (await shownNames(page))[0]!
  await expect(page.locator(`[data-node="${first}"] > span`).first()).toHaveText(first)
})

test('sorts by any column', async ({ page, request }) => {
  const rows = nodeRows(await snapshot(request))
  const byName = new Map(rows.map((r) => [r.name, r]))

  // Nodes with problems come first until someone sorts: errors, then
  // warnings, then by name (asked at the Phase 6 review).
  const problems = page.locator('.rk-gh [data-col="status"]')
  await expect(problems).toHaveAttribute('aria-label', /sorted descending/)
  await expect
    .poll(async () => {
      const latest = new Map(nodeRows(await snapshot(request)).map((r) => [r.name, r]))
      const shown = await shownNames(page)
      // Status sorts by tone since the Problems column went (Phase 10.1, M-02): errors, then warnings, then by name.
      const want = [...shown].sort((a, b) => (toneRank[latest.get(b)!.tone] ?? 0) - (toneRank[latest.get(a)!.tone] ?? 0) || compareNatural(a, b))
      return shown.join(' ') === want.join(' ')
    })
    .toBe(true)
  const name = page.locator('.rk-gh [data-col="name"]')
  await name.click()
  await expect(name).toHaveAttribute('aria-label', /sorted ascending/)
  expect(await shownNames(page)).toEqual(rows.map((r) => r.name).sort(compareNatural))
  await name.click()
  await expect(name).toHaveAttribute('aria-label', /sorted descending/)
  expect(await shownNames(page)).toEqual(
    rows
      .map((r) => r.name)
      .sort(compareNatural)
      .reverse(),
  )

  await page.locator('.rk-gh [data-col="cpu"]').click()
  await expect(page.locator('.rk-gh [data-col="cpu"]')).toHaveAttribute('aria-label', /sorted descending/)
  const shares = (await shownNames(page)).map((n) => pct(byName.get(n)!.cpu.requested, byName.get(n)!.cpu.allocatable))
  expect(shares).toEqual([...shares].sort((a, b) => b - a))

  await page.locator('.rk-gh [data-col="cpuFree"]').click()
  const frees = (await shownNames(page)).map((n) => free(byName.get(n)!.cpu))
  expect(frees).toEqual([...frees].sort((a, b) => b - a))

  await page.locator('.rk-gh [data-col="role"]').click()
  expect(byName.get((await shownNames(page))[0]!)!.role).toBe('control-plane')

  for (const col of ['status', 'cpuAlloc', 'memory', 'memAlloc', 'memFree', 'pods', 'age']) {
    const header = page.locator(`.rk-gh [data-col="${col}"]`)
    await header.click()
    await expect(header).toHaveAttribute('aria-label', /sorted/)
    await expect(page.locator('[data-node]')).toHaveCount(rows.length)
  }
})

test('filters by role and by search, which suggests as you type', async ({ page, request }) => {
  const rows = nodeRows(await snapshot(request))
  const cp = rows.filter((r) => r.role === 'control-plane')
  await page
    .getByRole('group', { name: 'Show nodes by role' })
    .getByRole('button', { name: /Control plane/ })
    .click()
  // Problems first, then by name: compare the sets.
  expect((await shownNames(page)).sort(compareNatural)).toEqual(cp.map((r) => r.name).sort(compareNatural))
  await expect(page.getByTestId('shown')).toHaveText(`Showing ${cp.length} of ${rows.length} nodes`)
  await expect(page).toHaveURL(/role=control-plane/)
  await page
    .getByRole('group', { name: 'Show nodes by role' })
    .getByRole('button', { name: /Workers/ })
    .click()
  await expect(page.locator('[data-node]')).toHaveCount(rows.length - cp.length)
  await page.getByRole('group', { name: 'Show nodes by role' }).getByRole('button', { name: /^All/ }).click()

  const target = rows.find((r) => r.role === 'worker')!.name
  const search = page.getByTestId('node-search')
  await search.fill(target)
  const expected = rows
    .filter((r) => matchesQuery(nodeTerms(r), queryWords(target)))
    .map((r) => r.name)
    .sort(compareNatural)
  expect((await shownNames(page)).sort(compareNatural)).toEqual(expected)
  await expect(page.getByTestId('shown')).toHaveText(`Showing ${expected.length} of ${rows.length} nodes`)

  // Suggestions complete what the nodes carry: a taint, picked by keyboard.
  const taint = rows.flatMap((r) => r.taints)[0]
  if (taint) {
    await search.fill(taint.key.slice(0, 6))
    const list = page.getByRole('listbox', { name: 'Suggestions' })
    await expect(list).toBeVisible()
    await expect(list.getByRole('option').first()).toContainText(taint.key.slice(0, 6))
    await search.press('ArrowDown')
    await search.press('Enter')
    const picked = (await search.inputValue()).trim()
    expect(picked.length).toBeGreaterThan(6)
    await expect(list).toHaveCount(0)
    const expectedPicked = rows
      .filter((r) => matchesQuery(nodeTerms(r), queryWords(picked)))
      .map((r) => r.name)
      .sort(compareNatural)
    expect((await shownNames(page)).sort(compareNatural)).toEqual(expectedPicked)
  }

  await search.fill('no-node-has-this-name')
  await expect(page.getByText('No nodes match this filter.')).toBeVisible()
})

test('narrows the nodes by label and taint, and keeps that in the link (P2-09)', async ({ page, request }) => {
  const rows = nodeRows(await snapshot(request))
  const taint = rows.flatMap((r) => r.taints.map((t) => ({ node: r.name, id: `${t.key}${t.value ? '=' + t.value : ''}:${t.effect}` })))[0]
  test.skip(!taint, 'no tainted node to pick')
  await page.getByRole('button', { name: /Select nodes by label and taint/ }).click()
  const picker = page.getByRole('group', { name: 'Select nodes by label and taint' })
  await expect(picker).toBeVisible()
  await picker.locator(`[data-taint="${taint!.id}"]`).click()
  await expect(picker.locator(`[data-taint="${taint!.id}"]`)).toHaveAttribute('aria-pressed', 'true')
  const expected = rows
    .filter((r) => r.taints.some((t) => `${t.key}${t.value ? '=' + t.value : ''}:${t.effect}` === taint!.id))
    .map((r) => r.name)
    .sort(compareNatural)
  await expect(picker.getByTestId('facet-match')).toHaveText(`${expected.length} of ${rows.length} nodes match`)
  await page.getByRole('button', { name: 'Done', exact: true }).click()
  expect((await shownNames(page)).sort(compareNatural)).toEqual(expected)
  await expect(page).toHaveURL(new RegExp(`taint=${encodeURIComponent(taint!.id).replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}`))
  // The chip removes the taint again.
  await page
    .getByTestId('facet-chips')
    .getByRole('button', { name: `Remove ${taint!.id}` })
    .click()
  await expect(page.locator('[data-node]')).toHaveCount(rows.length)
})

/** A menu inside the window, 16 px from its sides, the page not scrolling sideways (owner-13). */
async function insideWindow(page: Page, menu: Locator) {
  await expect(menu).toBeVisible()
  const box = (await menu.boundingBox())!
  const vw = await page.evaluate(() => document.documentElement.clientWidth)
  expect(box.x).toBeGreaterThanOrEqual(15.5)
  expect(box.x + box.width).toBeLessThanOrEqual(vw - 15.5)
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0)
  return { box, vw }
}

for (const width of [1280, 390]) {
  test.describe(`${width} px wide`, () => {
    test.use({ viewport: { width, height: 844 } })

    test(`the label-and-taint menu stays inside the window (owner-13)`, async ({ page }) => {
      const button = page.getByRole('button', { name: /^Select nodes by label and taint/ })
      // The button last in the toolbar, at its right, where a menu from its left edge, 640 px wide (or the window less 32 px), would leave the window.
      await button.evaluate((el) => {
        const picker = el.closest('.rk-dd')!.parentElement as HTMLElement
        picker.style.order = '99'
        picker.style.marginLeft = 'auto'
      })
      const b = (await button.boundingBox())!
      expect(b.x + Math.min(640, width - 32)).toBeGreaterThan(width - 16)
      await button.click()
      const { box, vw } = await insideWindow(page, page.getByRole('group', { name: 'Select nodes by label and taint' }))
      if (width === 1280) expect(box.width).toBeGreaterThanOrEqual(640)
      // On a phone it spans the window less the gutters.
      else expect(Math.abs(box.width - (vw - 32))).toBeLessThan(1)
      // The chips still work in it, and Done closes it.
      await page.getByRole('button', { name: 'Done', exact: true }).click()
      await expect(page.getByRole('group', { name: 'Select nodes by label and taint' })).toHaveCount(0)
    })

    if (width === 1280)
      test('vCPU and Memory (GB) head Requested, Allocatable and Free (owner-22, owner-26, owner-42)', async ({ page }) => {
        await expect(page.locator('[data-node]').first()).toBeVisible()
        await expect(page.locator('.rk-ghg .rk-thl')).toHaveText(['vCPU', 'Memory (GB)'])
        for (const [col, text, name] of [
          ['cpu', 'Requested', 'vCPU requested'],
          ['cpuAlloc', 'Allocatable', 'vCPU allocatable'],
          ['cpuFree', 'Free', 'vCPU free'],
          ['memory', 'Requested', 'Memory requested (GB)'],
          ['memAlloc', 'Allocatable', 'Memory allocatable (GB)'],
          ['memFree', 'Free', 'Memory free (GB)'],
        ]) {
          const head = page.locator(`.rk-gh [data-col="${col}"]`)
          await expect(head).toHaveText(text!)
          await expect(head).toHaveAttribute('aria-label', new RegExp(`^${name!.replace(/[()]/g, '\\$&')}: `))
        }
      })
  })
}

// owner-22, owner-26 to owner-28: the default columns at a laptop's width and two wider ones, in both densities.
for (const width of [1280, 1600, 1920]) {
  test.describe(`${width} px wide`, () => {
    test.use({ viewport: { width, height: 844 } })

    test('the default columns fit without a sideways scroll, nothing cut, and Node is no wider than its names need', async ({ page }) => {
      await expect(page.locator('[data-node]').first()).toBeVisible()
      const names = await shownNames(page)
      for (const density of ['comfortable', 'compact']) {
        await page.evaluate((d) => {
          document.querySelector('.rk')!.setAttribute('data-density', d)
          // Headless Chromium and Firefox hide the 11 px scrollbars that WebKit shows here, and Chrome and Edge
          // show on Windows: where the pane has none, it is given its width, so every browser tells.
          const pane = document.querySelector('main[aria-label="Nodes"]') as HTMLElement
          pane.style.paddingRight = `${Math.max(0, 11 - (pane.offsetWidth - pane.clientWidth))}px`
        }, density)
        // Sorted by each column in turn: a heading must fit with its arrow too. The density changes no width, so once.
        for (const sorted of density === 'compact' ? ['memory'] : ['cpu', 'cpuAlloc', 'cpuFree', 'memory', 'memAlloc', 'memFree', 'pods', 'reserved', 'age', 'role', 'status']) {
          await page.locator(`.rk-gh [data-col="${sorted}"]`).click()
          const fits = await page.evaluate(() => {
            const card = document.querySelector('[aria-label="Node list"] .rk-card') as HTMLElement
            // A heading or a cell cut with an ellipsis is wider inside than out; the name and Reserved may be.
            const cut = [...card.querySelectorAll<HTMLElement>('.rk-ghg .rk-thl, .rk-gh .rk-th, [data-node] > span')]
              .filter((el) => el.scrollWidth > el.clientWidth + 0.5)
              .map((el) => el.dataset.col ?? (el.parentElement!.className === 'rk-ghg' ? el.textContent! : String([...el.parentElement!.children].indexOf(el))))
              .filter((c) => !['0', 'name', '10'].includes(c))
            return { scroll: card.scrollWidth, width: card.clientWidth, cut: [...new Set(cut)] }
          })
          expect(fits.scroll, `${density}, sorted by ${sorted}`).toBe(fits.width)
          expect(fits.cut, `${density}, sorted by ${sorted}`).toEqual([])
        }
        // Node takes none of a wider window's spare width, whatever the window: no more than its longest name needs.
        const node = await page.evaluate(() => {
          const cells = [...document.querySelectorAll<HTMLElement>('[data-node] > span:first-child')]
          const heads = [...document.querySelectorAll<HTMLElement>('.rk-gh .rk-thc')].map((h) => h.getBoundingClientRect())
          const card = document.querySelector('[aria-label="Node list"] .rk-card') as HTMLElement
          return {
            widths: [...new Set(cells.map((c) => Math.round(c.getBoundingClientRect().width)))],
            cutNames: cells
              .map((c) => c.querySelector('.rk-pname') as HTMLElement)
              .filter((n) => n.scrollWidth > n.clientWidth + 0.5)
              .map((n) => n.getAttribute('title')!),
            titles: cells.map((c) => c.querySelector('.rk-pname')!.getAttribute('title')),
            spare: Math.abs(heads.at(-1)!.right - (card.getBoundingClientRect().left + card.clientLeft + card.clientWidth)),
          }
        })
        expect(node.widths, density).toHaveLength(1)
        expect(node.widths[0]!).toBeGreaterThanOrEqual(128)
        expect(node.widths[0]!).toBeLessThanOrEqual(nodeNameWidth(names.map((name) => ({ name }))))
        expect([...node.titles].sort()).toEqual([...names].sort())
        // The other columns take the spare width: none is left at the right.
        expect(node.spare).toBeLessThan(1)
        if (width > 1280) {
          expect(node.widths[0]!).toBe(nodeNameWidth(names.map((name) => ({ name }))))
          // Only a name the column at its widest is too narrow for, as kind's
          // 221b-e2e-control-plane, may be cut; its title has it whole.
          expect(
            node.cutNames.filter((name) => nodeNameWidth([{ name }]) < NODE_NAME_MAX),
            `${density}: names cut`,
          ).toEqual([])
        }
      }
    })
  })
}

/** What the Nodes table shows of its columns, in px from the left of the page (owner-43). */
async function columnContents(page: Page) {
  return page.evaluate(() => {
    const box = (n: Node) => {
      const r = document.createRange()
      r.selectNodeContents(n)
      const b = r.getBoundingClientRect()
      return { left: b.left, right: b.right }
    }
    const heads = [...document.querySelectorAll<HTMLElement>('.rk-gh .rk-th')]
    const rows = [...document.querySelectorAll<HTMLElement>('[data-node]')]
    const cols = heads.map((h, i) => {
      // The heading's text alone: the arrow's place beside it is empty until the column is sorted.
      const head = box(h.firstChild!)
      const cells = rows.map((r) => r.children[i] as HTMLElement).filter((c) => c.scrollWidth <= c.clientWidth)
      const at = cells.map((c) => box(c))
      const numbers = cells.map((c) => c.querySelector('.rk-meter > .rk-num') ?? c.querySelector('.rk-num') ?? c).map((n) => box(n).right)
      return { id: h.dataset.col!, left: Math.min(head.left, ...at.map((b) => b.left)), right: Math.max(head.right, ...at.map((b) => b.right)), head: head.right, numbers: Math.max(...numbers) }
    })
    const lines = [...document.querySelectorAll<HTMLElement>('.rk-ghg .rk-thl')].map((g) => {
      const b = g.getBoundingClientRect()
      return { text: g.textContent!, shown: g.innerText, left: b.left, right: b.right, cut: g.scrollWidth > g.clientWidth + 0.5 }
    })
    const card = document.querySelector('[aria-label="Node list"] .rk-card') as HTMLElement
    return { cols, lines, scroll: card.scrollWidth - card.clientWidth }
  })
}

const GROUP_COLS: Record<string, string[]> = { vCPU: ['cpu', 'cpuAlloc', 'cpuFree'], 'Memory (GB)': ['memory', 'memAlloc', 'memFree'] }

// owner-43: each group's columns together, and the groups clearly apart.
for (const width of [1280, 1600, 1920]) {
  test.describe(`${width} px wide`, () => {
    test.use({ viewport: { width, height: 844 } })

    test('the vCPU and Memory groups stand apart, their columns together and their numbers under the headings (owner-43)', async ({ page }) => {
      await expect(page.locator('[data-node]').first()).toBeVisible()
      for (const density of ['comfortable', 'compact']) {
        await page.evaluate((d) => {
          document.querySelector('.rk')!.setAttribute('data-density', d)
          // As above: every browser gets an 11 px scrollbar.
          const pane = document.querySelector('main[aria-label="Nodes"]') as HTMLElement
          pane.style.paddingRight = `${Math.max(0, 11 - (pane.offsetWidth - pane.clientWidth))}px`
        }, density)
        for (const sorted of density === 'compact' ? ['cpuFree'] : ['cpu', 'cpuAlloc', 'cpuFree', 'memory', 'memAlloc', 'memFree', 'pods']) {
          await page.locator(`.rk-gh [data-col="${sorted}"]`).click()
          const { cols, lines, scroll } = await columnContents(page)
          const what = `${density}, sorted by ${sorted}`
          expect(scroll, what).toBe(0)
          const groupOf = (id: string) => Object.entries(GROUP_COLS).find(([, ids]) => ids.includes(id))?.[0]
          const inside: number[] = []
          const around: number[] = []
          for (let i = 1; i < cols.length; i++) {
            const [a, b] = [groupOf(cols[i - 1]!.id), groupOf(cols[i]!.id)]
            if (!a && !b) continue
            ;(a === b ? inside : around).push(cols[i]!.left - cols[i - 1]!.right)
          }
          expect([inside.length, around.length], what).toEqual([4, 3])
          // At 1280 px with room to spare for nothing; from 1600 px the gaps take most of the spare width.
          expect(Math.min(...around), what).toBeGreaterThanOrEqual(Math.max(...inside) + 8)
          if (width > 1280) expect(Math.min(...around), what).toBeGreaterThanOrEqual(2.5 * Math.max(...inside))
          // Numbers end where their heading's text does, and a group's line starts and ends with its columns.
          for (const c of cols.filter((x) => groupOf(x.id))) expect(Math.abs(c.head - c.numbers), `${what}: ${c.id}`).toBeLessThanOrEqual(1)
          for (const l of lines) {
            const own = cols.filter((c) => groupOf(c.id) === l.text)
            expect(Math.abs(l.left - own[0]!.left), `${what}: ${l.text}'s line starts`).toBeLessThanOrEqual(1)
            expect(Math.abs(l.right - own.at(-1)!.right), `${what}: ${l.text}'s line ends`).toBeLessThanOrEqual(1)
          }
          // Shown in capitals, but vCPU as it is written.
          expect(lines.map((l) => l.shown)).toEqual(['vCPU', 'MEMORY (GB)'])
        }
      }

      // With one column of each group: the gaps stay, and the heading fits.
      await page.getByRole('button', { name: /^Columns/ }).click()
      for (const name of ['vCPU: Requested', 'vCPU: Allocatable', 'Memory: Requested', 'Memory: Allocatable']) await page.getByRole('checkbox', { name }).uncheck()
      await page.keyboard.press('Escape')
      await expect(page.locator('.rk-gh [data-col="cpu"]')).toHaveCount(0)
      const one = await columnContents(page)
      expect(one.scroll).toBe(0)
      expect(one.lines.map((l) => [l.text, l.cut])).toEqual([
        ['vCPU', false],
        ['Memory (GB)', false],
      ])
      const i = one.cols.findIndex((c) => c.id === 'cpuFree')
      expect(one.cols.slice(i, i + 2).map((c) => c.id)).toEqual(['cpuFree', 'memFree'])
      for (const l of one.lines) expect(l.right - Math.max(...one.cols.filter((c) => GROUP_COLS[l.text]!.includes(c.id)).map((c) => c.right))).toBeLessThanOrEqual(1)
      expect(one.lines[1]!.left - one.lines[0]!.right).toBeGreaterThanOrEqual(29)
      expect(one.lines[0]!.left - one.cols[i - 1]!.right).toBeGreaterThanOrEqual(29)
      expect(one.cols[i + 2]!.left - one.lines[1]!.right).toBeGreaterThanOrEqual(29)
    })
  })
}

test('hides taints, zone, labels and kubelet until picked, and remembers the choice', async ({ page }) => {
  for (const col of DEFAULT_HIDDEN) await expect(page.locator(`.rk-gh [data-col="${col}"]`)).toHaveCount(0)
  const menuButton = page.getByRole('button', { name: /^Columns/ })
  await expect(menuButton).not.toContainText('/')
  await menuButton.click()
  await page.getByRole('checkbox', { name: 'Zone' }).check()
  await page.getByRole('checkbox', { name: 'Labels' }).check()
  await page.getByRole('checkbox', { name: 'Pods' }).uncheck()
  await expect(page.locator('.rk-gh [data-col="zone"]')).toBeVisible()
  await expect(page.locator('.rk-gh [data-col="labels"]')).toBeVisible()
  await expect(page.locator('.rk-gh [data-col="pods"]')).toHaveCount(0)
  await page.keyboard.press('Escape')
  await expect(page.getByRole('group', { name: 'Columns to show' })).toHaveCount(0)
  await expect(menuButton).toBeFocused()
  await expect(menuButton).toContainText('13/16')

  await page.reload()
  await expect(page.locator('.rk-gh [data-col="name"]')).toBeVisible()
  await expect(page.locator('.rk-gh [data-col="zone"]')).toBeVisible()
  await expect(page.locator('.rk-gh [data-col="pods"]')).toHaveCount(0)
  await expect(page.locator('.rk-gh [data-col="kubelet"]')).toHaveCount(0)

  await page.getByRole('button', { name: /^Columns/ }).click()
  await page.getByRole('button', { name: 'Reset to default' }).click()
  await page.getByRole('button', { name: 'Done', exact: true }).click()
  await expect(page.locator('.rk-gh [data-col="zone"]')).toHaveCount(0)
  await expect(page.locator('.rk-gh [data-col="pods"]')).toBeVisible()
  await expect(menuButton).not.toContainText('/')
})

test('exports what is on screen to Excel', async ({ page, request }) => {
  const snap = await snapshot(request)
  const rows = nodeRows(snap)
  // A filter, a sort and a hidden column, so the sheet has to follow all three.
  await page
    .getByRole('group', { name: 'Show nodes by role' })
    .getByRole('button', { name: /Workers/ })
    .click()
  await page.locator('.rk-gh [data-col="memory"]').click()
  await page.getByRole('button', { name: /^Columns/ }).click()
  await page.getByRole('checkbox', { name: 'Pods' }).uncheck()
  await page.keyboard.press('Escape')

  const names = await shownNames(page)
  await page.getByRole('button', { name: /^Export/ }).click()
  const [download] = await Promise.all([page.waitForEvent('download'), page.getByRole('button', { name: 'Excel' }).click()])
  expect(download.suggestedFilename()).toMatch(new RegExp(`^${snap.cluster!.name.toLowerCase().replace(/[^a-z0-9]+/g, '-')}-nodes-\\d{8}-\\d{4}\\.xlsx$`))
  const sheet = readSheet(readFileSync(await download.path()))

  const byName = new Map(rows.map((r) => [r.name, r]))
  const expected = exportTable(
    names.map((n) => byName.get(n)!),
    visibleColumns(NODE_COLUMNS, new Set([...DEFAULT_HIDDEN, 'pods']), false),
    Date.now(),
  )
  expect(sheet[0]).toEqual(expected.head)
  expect(sheet.slice(1).map((r) => r[0])).toEqual(names)
  expect(sheet.length - 1).toBe(names.length)
  // Same values, apart from usage, which moves between reads.
  const usage = new Set(expected.head.flatMap((h, i) => (/in use/.test(h) ? [i] : [])))
  const strip = (rows: unknown[][]) => rows.map((r) => r.map((v, i) => (usage.has(i) ? 0 : (v ?? null))))
  expect(strip(sheet.slice(1))).toEqual(strip(expected.rows.map((r) => r.map((v) => (v === '' ? null : v)))))
})

test('exports what is on screen as JSON', async ({ page, request }) => {
  const rows = nodeRows(await snapshot(request))
  await page.locator('.rk-gh [data-col="name"]').click() // descending
  await page.getByRole('button', { name: /^Columns/ }).click()
  await page.getByRole('checkbox', { name: 'Taints' }).check()
  await page.keyboard.press('Escape')
  const names = await shownNames(page)

  await page.getByRole('button', { name: /^Export/ }).click()
  const [download] = await Promise.all([page.waitForEvent('download'), page.getByRole('button', { name: 'JSON' }).click()])
  expect(download.suggestedFilename()).toMatch(/-nodes-\d{8}-\d{4}\.json$/)
  const got = JSON.parse(readFileSync(await download.path(), 'utf8')) as Record<string, unknown>[]

  const byName = new Map(rows.map((r) => [r.name, r]))
  const hidden = new Set(DEFAULT_HIDDEN)
  hidden.delete('taints')
  const expected = exportTable(
    names.map((n) => byName.get(n)!),
    visibleColumns(NODE_COLUMNS, hidden, false),
    Date.now(),
  ).json
  expect(got.map((r) => r['Node'])).toEqual(names)
  expect(Object.keys(got[0]!)).toEqual(Object.keys(expected[0]!))
  expect(got[0]!['Taints']).toEqual(expected[0]!['Taints'])
  const strip = (rows: Record<string, unknown>[]) => rows.map((r) => Object.fromEntries(Object.entries(r).filter(([k]) => !/in use/.test(k))))
  expect(strip(got)).toEqual(strip(expected))
})

test('exports what is on screen as CSV, with the columns shown', async ({ page }) => {
  await page.getByRole('button', { name: /^Columns/ }).click()
  await page.getByRole('checkbox', { name: 'Zone' }).check()
  await page.keyboard.press('Escape')
  const names = await shownNames(page)
  await page.getByRole('button', { name: /^Export/ }).click()
  const [download] = await Promise.all([page.waitForEvent('download'), page.getByRole('button', { name: 'CSV' }).click()])
  expect(download.suggestedFilename()).toMatch(/-nodes-\d{8}-\d{4}\.csv$/)
  const text = readFileSync(await download.path(), 'utf8')
  expect(text.startsWith('\uFEFF')).toBe(true)
  const lines = text.slice(1).split('\r\n').filter(Boolean)
  expect(lines[0]).toBe(
    'Node,Role,Status,vCPU requested,vCPU requested %,vCPU in use,vCPU allocatable,vCPU free,Memory requested (GB),Memory requested %,Memory in use (GB),Memory allocatable (GB),Memory free (GB),Pods,Pod capacity,vCPU reserved,Memory reserved (GB),Zone,Joined',
  )
  expect(lines.length - 1).toBe(names.length)
  expect(lines.slice(1).map((l) => l.split(',')[0])).toEqual(names)
})

test('opens node details with Enter and closes them with Escape', async ({ page, request }) => {
  const snap = await snapshot(request)
  const target = nodeRows(snap).find((r) => r.role === 'worker')!
  const row = page.locator(`[data-node="${target.name}"]`)
  await row.focus()
  await page.keyboard.press('Enter')

  const panel = page.getByTestId('node-panel')
  await expect(panel).toBeVisible()
  await expect(panel.getByRole('heading', { level: 2 })).toHaveText(target.name)
  await expect(page.getByRole('button', { name: 'Close node details' })).toBeFocused()
  await expect(row).toHaveAttribute('aria-selected', 'true')

  // Status first, then taints and labels, the resources, then the system (the Actions section went on October 30, 2026: the Tools menu has cordon and drain).
  // Facts and Variables come once the console has answered for them.
  await expect.poll(async () => (await panel.locator('h3').allTextContents()).filter((h) => h !== 'Problems')).toEqual(['Status', 'vCPU', 'Memory', 'Pods', 'Taints', 'Labels', 'System', 'Facts', 'Variables'])
  await expect(panel.getByTestId('node-status')).toContainText(target.status)
  await expect(panel.getByTestId('node-status')).toContainText('worker')
  await expect(panel.getByRole('region', { name: 'Taints' })).toBeVisible()
  for (const k of ['Uptime', 'Internal IP', 'Zone', 'OS', 'Kernel', 'Kubelet', 'Runtime', 'Architecture', 'Joined']) {
    await expect(panel.locator('dt', { hasText: new RegExp(`^${k}$`) })).toBeVisible()
  }
  await expect(panel.locator('dt', { hasText: /^Internal IP$/ }).locator('+ dd')).toHaveText(target.internalIP)
  await expect(panel).toContainText(target.kubelet)
  // Resources as plain sections, not tiles.
  const cpu = panel.getByTestId('resource-vcpu')
  await expect(cpu.locator('dt')).toHaveText(['Total on the node', 'Reserved for the system', 'Reserved for Kubernetes', 'Allocatable', 'Requested', 'Free to schedule', 'In use', 'Limits'])
  await expect(cpu.locator('dt', { hasText: 'Free to schedule' }).locator('+ dd')).toContainText(fVCPU(free(target.cpu)))
  await expect(panel.getByTestId('resource-memory').locator('dt', { hasText: 'Allocatable' }).locator('+ dd')).toContainText(fMem(target.memory.allocatable))
  await expect(panel.getByTestId('resource-pods').locator('dt', { hasText: 'Capacity' }).locator('+ dd')).toContainText(String(target.pods.capacity))
  await expect(panel.locator('.rk-card')).toHaveCount(0)
  // Uptime from the kubelet, when the server may ask it.
  if (snap.cluster!.uptime === 'available') {
    await expect(panel.locator('dt', { hasText: /^Uptime$/ }).locator('+ dd')).toContainText(/booted \d{4}-\d{2}-\d{2}/, { timeout: 40_000 })
  }
  // kubernetes.io labels are hidden until asked for.
  const system = Object.keys(target.labels).filter((k) => /^(beta\.kubernetes\.io|kubernetes\.io|node\.kubernetes\.io)\//.test(k))
  if (system.length) {
    await expect(panel.getByText(system[0]!, { exact: true })).toHaveCount(0)
    await panel.getByRole('button', { name: `Show ${system.length} kubernetes.io labels` }).click()
    await expect(panel.locator('.rk-chip', { hasText: system[0]! }).first()).toBeVisible()
  }
  // The panel lies over the table, which keeps every column (asked at the Phase 4 review).
  await expect(page.locator('.rk-gh [data-col="cpuAlloc"]')).toHaveCount(1)
  // The node links to its pods (P2-09), and shows its YAML (P2-08).
  await expect(panel.getByTestId('node-pods-link')).toHaveAttribute('href', `#/pods?node=${target.name}`)
  await panel.locator('[data-dtab="yaml"]').click()
  await expect(panel.getByTestId('yaml')).toContainText('kind: Node')
  await expect(panel.getByTestId('yaml')).toContainText(`name: ${target.name}`)
  await expect(panel.getByRole('region', { name: 'YAML' })).not.toContainText('managedFields')
  // Apart from managed fields (and what changes between two reads), the
  // YAML is what kubectl shows (P2-08).
  const yaml = await (await request.get(`/api/v1/yaml/nodes/${target.name}`)).text()
  expect(yaml).not.toContain('managedFields')
  if (inKind) expect(stableYAML(yaml)).toBe(stableYAML(await kubectlYAML('node', target.name)))
  await panel.locator('[data-dtab="details"]').click()
  await expect(panel.getByTestId('node-status')).toBeVisible()

  await page.keyboard.press('Escape')
  await expect(panel).toHaveCount(0)
  await expect(row).toBeFocused()
  await expect(page.locator('.rk-gh [data-col="cpuAlloc"]')).toBeVisible()
})

test('marks a node whose address is outside networkPolicy.nodeCIDRs, which keeps SSH from it (owner-1)', async ({ page, request }) => {
  const target = nodeRows(await snapshot(request)).find((r) => r.role === 'worker')!
  // The console is told the chart's list while SSH is on (SSH_NODE_CIDRS);
  // the simulator's console has none, so the page is given one.
  let cidrs = ['203.0.113.0/24']
  await page.route(/\/api\/v1\/(clusters\/[^/]+\/)?toolbox(\?|$)/, async (route) => {
    const res = await route.fetch()
    const body = (await res.json()) as { ssh?: Record<string, unknown> }
    expect(res.status(), JSON.stringify(body)).toBe(200)
    expect(body.ssh?.enabled).toBe(true)
    await route.fulfill({ response: res, json: { ...body, ssh: { ...body.ssh, nodeCIDRs: cidrs } } })
  })
  // A new page: what the old one read of the toolbox is not kept.
  await page.reload()
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
  await page.locator(`[data-node="${target.name}"]`).click()
  const panel = page.getByTestId('node-panel')
  await expect(panel.getByTestId('ssh-policy-note')).toHaveText(
    `SSH blocked by the network policy: ${target.internalIP} is outside networkPolicy.nodeCIDRs. Add ${target.internalIP}/32 to it, or the node's subnet; the console opens no SSH connection outside that list.`,
  )
  // Inside the list, nothing is said.
  cidrs = [`${target.internalIP}/32`]
  const asked = page.waitForResponse(/\/api\/v1\/(clusters\/[^/]+\/)?toolbox(\?|$)/)
  await page.reload()
  await asked
  await expect(panel.getByRole('heading', { level: 2 })).toHaveText(target.name)
  await expect(panel.getByTestId('node-status')).toBeVisible()
  await expect(panel.getByTestId('ssh-policy-note')).toHaveCount(0)
})

test('sends security headers', async ({ request }) => {
  const res = await request.get('/')
  const h = res.headers()
  expect(h['content-security-policy']).toContain("default-src 'self'")
  expect(h['content-security-policy']).toContain("frame-ancestors 'none'")
  expect(h['x-content-type-options']).toBe('nosniff')
  expect(h['x-frame-options']).toBe('DENY')
  expect(h['referrer-policy']).toBe('no-referrer')
})

test("sends the app's files compressed, and never a page (check-29)", async ({ page, request }) => {
  const html = await (await request.get('/')).text()
  const script = /<script type="module"[^>]* src="([^"]+)"/.exec(html)![1]!
  const gz = await request.get(script, { headers: { 'Accept-Encoding': 'gzip' } })
  expect(gz.headers()).toMatchObject({ 'content-encoding': 'gzip', 'content-type': 'text/javascript; charset=utf-8', vary: 'Accept-Encoding', 'cache-control': 'public, max-age=31536000, immutable' })
  const plain = await request.get(script, { headers: { 'Accept-Encoding': 'identity' } })
  expect(plain.headers()['content-encoding']).toBeUndefined()
  expect(plain.headers()).toMatchObject({ 'content-type': 'text/javascript; charset=utf-8', vary: 'Accept-Encoding' })
  expect(plain.headers().etag).not.toBe(gz.headers().etag)
  expect((await plain.body()).equals(await gz.body())).toBe(true)
  expect(Number(gz.headers()['content-length'])).toBeLessThan(Number(plain.headers()['content-length']) / 3)
  expect((await request.get(gz.url() + '.gz')).status()).toBe(404)
  for (const at of ['/', '/report']) expect((await request.get(at, { headers: { 'Accept-Encoding': 'gzip' } })).headers()['content-encoding'], at).toBeUndefined()
  // The browser runs what it unpacked.
  await expect(page.locator('[data-node]').first()).toBeVisible()
})

test.describe('on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true })

  test('fits 390 px without scrolling sideways', async ({ page }) => {
    const overflow = () => page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
    await expect(page.locator('[data-node]').first()).toBeVisible()
    expect(await overflow()).toBeLessThanOrEqual(0)
    await page.locator('[data-node] .rk-pname').first().click()
    await expect(page.getByTestId('node-panel')).toBeVisible()
    expect(await overflow()).toBeLessThanOrEqual(0)
    await page.getByTestId('node-panel').evaluate((el) => Promise.all(el.getAnimations({ subtree: true }).map((a) => a.finished)))
    const box = await page.getByTestId('node-panel').boundingBox()
    expect(box!.x).toBeGreaterThanOrEqual(0)
    expect(box!.x + box!.width).toBeLessThanOrEqual(390.5)
    await page.keyboard.press('Escape')
    await page.getByTestId('admin-link').click()
    await page.locator('[data-admin-page=settings]').click()
    await expect(page.getByTestId('settings-page')).toBeVisible()
    expect(await overflow()).toBeLessThanOrEqual(0)
  })
})

test('the fleets beside the table filter it, show their descriptions, and an administrator keeps them there (R2-02, R2-11, owner-9)', async ({ page, request }) => {
  const names = nodeRows(await snapshot(request))
    .map((r) => r.name)
    .sort(compareNatural)
  const one = names[0]!
  const put = (fleets: unknown[]) => page.evaluate(async (body) => (await fetch('/api/v1/fleets', { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ fleets: body }) })).status, fleets)
  expect(await put([{ id: 'one', name: 'One node', color: 1, labels: [], taints: [], kind: 'nodes', nodes: [one] }])).toBe(200)
  try {
    const aside = page.getByTestId('node-fleets')
    await expect(aside.getByTestId('node-fleet-count')).toHaveText('1')
    // Picking the fleet narrows the table to its node, in the URL too.
    await aside.getByTestId('node-fleet-check').check()
    await expect.poll(() => shownNames(page)).toEqual([one])
    await expect(page).toHaveURL(/fleet=one/)
    await aside.getByTestId('node-fleet-all').click()
    await expect.poll(async () => (await shownNames(page)).length).toBe(names.length)
    // The editor from the Nodes tab: a deploy label is kept with the fleet (R2-11).
    await aside.getByTestId('node-fleet-edit').click()
    const editor = page.getByTestId('fleet-editor')
    await editor.getByTestId('fleet-deploy').fill('fleet')
    await editor.getByTestId('fleet-save').click()
    await expect(editor).toContainText('key=value')
    await editor.getByTestId('fleet-deploy').fill('fleet=edge')
    await editor.getByTestId('fleet-desc').fill('The one node at the edge')
    await editor.getByTestId('fleet-save').click()
    await expect(editor).toHaveCount(0)
    // Under the name, the description; not the labels, nor the deploy label, which the editor keeps (owner-9).
    await expect(aside.getByTestId('node-fleet-desc')).toHaveText('The one node at the edge')
    await expect(aside).not.toContainText('deploys to')
    const saved = (await (await request.get('/api/v1/settings')).json()) as { fleets?: Record<string, { id: string; deploy?: string }[]> }
    expect(saved.fleets?.local?.find((f) => f.id === 'one')?.deploy).toBe('fleet=edge')
    // A new fleet from here.
    await aside.getByTestId('node-fleet-new').click()
    await page.getByTestId('fleet-editor').getByTestId('fleet-name').fill('Everything')
    await page.getByTestId('fleet-editor').getByTestId('fleet-labels-input').fill('kubernetes.io/os=')
    await page.getByTestId('fleet-editor').getByTestId('fleet-labels-suggestions').locator('[data-suggestion^="kubernetes.io/os="]').first().click()
    await page.getByTestId('fleet-editor').getByTestId('fleet-save').click()
    await expect(aside.getByTestId('node-fleet-count')).toHaveCount(2)
    // A fleet without a description has no line under its name.
    await expect(aside.getByTestId('node-fleet-desc')).toHaveCount(1)
  } finally {
    await put([])
  }
})

test("picked nodes use the Fleets tab's bar and dialog, and go to an SSH pairing (asked October 30, 2026)", async ({ page, request }) => {
  const rows = nodeRows(await snapshot(request))
  const [a, b] = [rows[0]!, rows[1]!]
  const pick = (name: string) => page.locator(`[data-node="${name}"]`).getByTestId('fleet-pick-node')
  const bar = page.getByTestId('fleet-nodebar')
  await page.goto('/#/nodes')
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
  await expect(bar).toHaveCount(0)
  await pick(a.name).check()
  await expect(bar).toContainText('Picked 1 node')
  // Picking does not open the row's panel.
  await expect(page.getByTestId('node-panel')).toHaveCount(0)
  await pick(b.name).check()
  await expect(bar).toContainText('Picked 2 nodes')
  // The picks stay while another tab is open.
  await page.locator('[data-tab="pods"]').first().click()
  await page.locator('[data-tab="nodes"]').first().click()
  await expect(bar).toContainText('Picked 2 nodes')
  await expect(pick(a.name)).toBeChecked()
  // A fleet of the two: the Fleets tab's dialog, a list by default.
  await bar.getByTestId('fleet-nodebar-new').click()
  const fleet = page.getByTestId('fleet-nodes')
  await expect(fleet).toContainText('New fleet from 2 nodes')
  await expect(fleet.getByTestId('fleet-nodes-list')).toBeChecked()
  await page.keyboard.press('Escape')
  await expect(fleet).toHaveCount(0)
  await expect(bar).toContainText('Picked 2 nodes')
  // Pair for SSH needs Watson; without it the button says why.
  const pair = bar.getByTestId('fleet-nodebar-ssh')
  if (await pair.isEnabled()) {
    await pair.click()
    const dlg = page.getByTestId('tool-dialog')
    await expect(dlg).toContainText('Pair 2 nodes for SSH')
    await expect(dlg.getByTestId('tool-ssh-nodes')).toContainText(a.name)
    await page.keyboard.press('Escape')
    await expect(dlg).toHaveCount(0)
  } else {
    await expect(pair).toHaveAttribute('title', /Watson/)
  }
  await bar.getByTestId('fleet-nodebar-cancel').click()
  await expect(bar).toHaveCount(0)
  await expect(pick(a.name)).not.toBeChecked()
})

test("the Node heading picks every node in view, the bar collects their facts, and a fleet's drawer has Tools for its nodes (asked November 4, 2026)", async ({ page, request }) => {
  const names = nodeRows(await snapshot(request))
    .map((r) => r.name)
    .sort(compareNatural)
  const bar = page.getByTestId('fleet-nodebar')
  const all = page.getByTestId('fleet-pick-all')
  await page.goto('/#/nodes')
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
  await expect(all).not.toBeChecked()
  await all.check()
  await expect(bar).toContainText(`Picked ${names.length} nodes`)
  // Collect facts asks Watson and says so (owner-45), whatever this console's Automation allows.
  await bar.getByTestId('fleet-nodebar-facts').click()
  await expect(page.locator('.rk-toast')).toContainText(/the card is in Watson|Could not ask for the facts/, { timeout: 30_000 })
  await all.uncheck()
  await expect(bar).toHaveCount(0)

  // A fleet's drawer: the wrench lists Pair for SSH and Collect facts for its nodes.
  const one = names[0]!
  const put = (fleets: unknown[]) => page.evaluate(async (body) => (await fetch('/api/v1/fleets', { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ fleets: body }) })).status, fleets)
  expect(await put([{ id: 'tools', name: 'Tools fleet', color: 2, labels: [], taints: [], kind: 'nodes', nodes: [one] }])).toBe(200)
  // Watson runs where Sherlock is on: the tools open through it.
  const sherlock = { clusters: { local: true }, model: 'claude-opus-5-5', dailyUSD: 20, monthlyUSD: 200 }
  const same = { 'Sec-Fetch-Site': 'same-origin' }
  expect((await page.request.put('/api/v1/sherlock/config', { data: sherlock, headers: same })).status()).toBe(200)
  try {
    await page.reload()
    await page.getByTestId('node-fleets').getByTestId('node-fleet-edit').click()
    const editor = page.getByTestId('fleet-editor')
    await editor.getByTestId('tools-fleet-Tools fleet').click()
    const menu = page.getByTestId('tools-menu')
    await expect(menu).toContainText('Tools for fleet Tools fleet · 1 node')
    await expect(menu.getByTestId('tool-ssh-pair')).toBeVisible()
    await expect(menu.getByTestId('tool-facts')).toBeVisible()
    await page.keyboard.press('Escape')
  } finally {
    await put([])
    await page.request.put('/api/v1/sherlock/config', { data: { ...sherlock, clusters: {} }, headers: same })
  }
})
