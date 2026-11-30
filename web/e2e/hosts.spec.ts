// Hosts outside Kubernetes (Phase 12, docs/automation.md): added from the
// Nodes tab, their key's fingerprint confirmed before any credential is
// sent, paired with a password through sudo once its card in Watson is
// approved (owner-45), then nodes for Automation, their facts read once
// another is, and removed. The host is the simulator's fake SSH host, started here.
import { spawn, type ChildProcess } from 'node:child_process'
import { expect, test } from './test'
import { approveCard, askedCard } from './cards'
import { inKind } from './cluster'

const SAME = { 'Sec-Fetch-Site': 'same-origin' }

test.skip(inKind, 'the fake host runs beside the simulator, which the kind cluster cannot reach')

let host: ChildProcess | undefined
let port = 0

test.beforeAll(async () => {
  host = spawn('../bin/221b-sim', ['-ssh-host', '127.0.0.1:0', '-ssh-host-only'])
  port = await new Promise<number>((resolve, reject) => {
    let said = ''
    const timer = setTimeout(() => reject(new Error(`the fake host did not start: ${said}`)), 10_000)
    host!.stderr!.on('data', (b: Buffer) => {
      said += b.toString()
      const m = /fake SSH host on 127\.0\.0\.1:(\d+)/.exec(said)
      if (m) {
        clearTimeout(timer)
        resolve(Number(m[1]))
      }
    })
  })
})

test.afterAll(() => {
  host?.kill()
})

test('a host is added, its key confirmed, paired with a password, a node for Automation, and removed', async ({ page, request }) => {
  const name = `e2e-host-${Date.now()}-${test.info().workerIndex}`
  await page.goto('/#/nodes')
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
  await page.getByTestId('host-add').click()
  const dialog = page.getByTestId('host-dialog')
  // One plain paragraph says how to fill the Hosts field (owner-16).
  await expect(dialog.getByTestId('host-intro')).toHaveText(
    'Add hosts that do not belong to any Kubernetes cluster under this console. Ensure that networkPolicy.nodeCIDRs in values.yaml allows the console to reach these hosts. Use IP addresses or DNS names, separated by spaces, tabs, commas or semicolons. A host is named after its address; use name=address to give it another name.',
  )
  await dialog.getByTestId('host-list').fill(`${name}=127.0.0.1`)
  await dialog.getByTestId('host-port').fill(String(port))
  // A host has no labels (owner-17): it is in a fleet only when the fleet lists it.
  await expect(dialog.getByTestId('host-labels')).toHaveCount(0)
  // The account to pair with comes with the host; it is sent once the key is trusted (owner-18's texts).
  await expect(dialog).toContainText('No action will be taken until the next step.')
  await expect(dialog.getByTestId('host-cred-intro')).toHaveText(
    'Provide an account with sudo or root. Once the pairing is approved in Watson, the console will sign in once, run the pairing as root and then log in with its own certificate. Until then the credentials are kept in the server’s memory alone. They are not stored, logged or shown anywhere.',
  )
  await dialog.getByTestId('host-cred-user').fill('admin')
  await dialog.getByTestId('host-cred-password').fill('not-the-password')
  await expect(dialog.getByText('Sudo password, if required')).toBeVisible()
  await expect(dialog).toContainText('It will be given to sudo on its standard input, not on a command line.')
  await dialog.getByTestId('host-next').click()

  // The fingerprint, never the key, and the command to compare it with.
  await expect(dialog.getByTestId('host-fingerprint')).toHaveText(/^SHA256:[A-Za-z0-9+/]{43}$/)
  await expect(dialog.getByTestId('host-keygen')).toContainText('ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub')
  await expect(dialog).not.toContainText('AAAA')
  const fingerprint = (await dialog.getByTestId('host-fingerprint').textContent())!
  await expect(dialog.getByTestId('host-trust')).toHaveText('Trust this key and send to Watson')
  await dialog.getByTestId('host-trust').click()
  await expect(dialog).toHaveCount(0)

  // Its card has the host, its pinned key and the account, and not its
  // password; nothing is sent to the host before it is approved. A wrong
  // password is refused then.
  const summary = `pair host ${name}`
  const card = askedCard(page, summary)
  await expect(card.getByTestId('watson-impact')).toContainText(`${name} at 127.0.0.1, port ${port}: host key ${fingerprint}`, { timeout: 15_000 })
  await expect(card.getByTestId('watson-impact')).toContainText('once as admin, with a password')
  await expect(card.getByTestId('watson-holds')).toContainText('must then be entered again')
  await expect(card.getByTestId('watson-edit')).toHaveCount(0)
  await expect(card.getByTestId('watson-dryrun')).toHaveCount(0)
  expect(await page.content()).not.toContain('not-the-password')
  expect((await (await request.get('/api/v1/hosts')).json()).hosts).toContainEqual(expect.objectContaining({ name, state: 'pending' }))
  const failed = await approveCard(page, summary, 'failed')
  await expect(failed).toContainText("refused admin's password")

  // Again, from its row, with the right one. The panel came up over the
  // page: a reload docks it again.
  await page.goto('/#/nodes?role=host')
  await page.reload()
  await page.locator(`[data-node="${name}"]`).click()
  await page.getByTestId('host-next-step').click()
  await expect(dialog).toHaveAttribute('data-step', 'pair')
  await dialog.getByTestId('host-cred-user').fill('admin')
  await dialog.getByTestId('host-cred-password').fill('host-password')
  await dialog.getByTestId('host-pair').click()
  await expect(dialog).toHaveCount(0)
  const paired = await approveCard(page, summary)
  await expect(paired).toContainText(`${name}: paired; the console logs in as root`)
  expect(await page.content()).not.toContain('host-password')

  // On the Nodes tab, tagged a host, with Hosts among the roles.
  await page.goto('/#/nodes?role=host')
  await page.reload()
  const row = page.locator(`[data-node="${name}"]`)
  await expect(row).toBeVisible()
  await expect(row.locator('.rk-role')).toHaveText('host')
  await expect(page.getByRole('group', { name: 'Show nodes by role' }).getByRole('button', { name: /Hosts/ })).toHaveAttribute('aria-pressed', 'true')

  // Pairing read nothing, and its drawer says so (owner-44): it is paired,
  // Refresh asks for approval, and the job Node facts is off.
  const details = page.getByTestId('node-panel')
  await row.click()
  await expect(details.getByTestId('node-facts-note')).toHaveText(
    'Not read yet.It is paired for SSH, which reads nothing by itself. Refresh asks for approval to read its facts now, and the job Node facts reads them on its schedule once it is turned on (it is off).',
  )
  await page.keyboard.press('Escape')
  await expect(details).toHaveCount(0)

  // Automation sees it paired.
  const fleets = await (await request.get('/api/v1/automation/fleets')).json()
  const all = fleets.fleets.at(-1)
  expect(all.nodes).toContainEqual(expect.objectContaining({ name, host: true, paired: true, loginUser: 'root' }))

  // Its facts are read over SSH once their card, which shows the script,
  // is approved.
  await row.click()
  await expect(page.getByTestId('node-facts')).not.toContainText('debian')
  await page.getByTestId('node-facts-refresh').click()
  const facts = askedCard(page, `read the facts of ${name}`)
  await expect(facts.getByTestId('watson-object')).toContainText('The script it runs', { timeout: 15_000 })
  await expect(page.getByTestId('node-facts-refresh')).toHaveText('Waiting in Watson…')
  await approveCard(page, `read the facts of ${name}`)
  await expect(page.getByTestId('node-facts')).toContainText('debian')
  await expect(page.getByTestId('node-facts-refresh')).toHaveText('Refresh')
  await page.goto('/#/nodes?role=host')
  await page.reload()

  // The job's run reads them too, with no card, and names it in its
  // report; the drawer says when they were read (owner-44).
  const started = await request.post('/api/v1/jobs/node-facts/run', { headers: SAME })
  expect(started.status(), await started.text()).toBe(202)
  const run = `/api/v1/runs/${(await started.json()).id}`
  await expect.poll(async () => (await (await request.get(run)).json()).status, { timeout: 60_000 }).toBe('ok')
  expect((await (await request.get(run)).json()).report).toMatch(new RegExp(`\\*\\*Read:\\*\\* .*${name}`))
  await row.click()
  await expect(details.getByTestId('node-facts')).toContainText('os.familydebian')
  await expect(details.getByTestId('node-facts-note')).toContainText('over SSH as nobody.')
  await expect(details.getByTestId('node-facts-age')).toHaveAttribute('data-tone', 'muted')
  await page.keyboard.press('Escape')
  await expect(details).toHaveCount(0)

  // Its details, then Remove, with the cleanup command shown first.
  const panel = page.getByTestId('node-panel')
  await row.click()
  await expect(panel).toHaveAttribute('data-host', 'true')
  await expect(panel.getByTestId('node-status')).toContainText('Paired')
  await expect(panel.getByTestId('host-connection')).toContainText(`127.0.0.1:${port}`)
  await expect(panel.getByTestId('host-connection')).toContainText('SHA256:')
  await expect(panel.getByRole('region', { name: 'Labels' })).toHaveCount(0)
  await expect(panel).not.toContainText('AAAA')
  await panel.getByTestId('host-remove').click()
  await expect(page.getByTestId('host-cleanup')).toContainText("sudo sh <<'221B-CLEANUP'")
  await page.getByTestId('confirm-ok').click()
  await expect(row).toHaveCount(0)
})
