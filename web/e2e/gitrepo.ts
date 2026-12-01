// A small git repository served from this machine, so that the tests of a
// source from git depend on neither github.com nor the size of a real
// repository: reading the whole of ucesys/221b (about 31 MB), once for the
// look-over and once for each save, took most of a test's 30 s.
//
// The console is asked for nothing special. It reads no repository on the
// loopback and none over plain HTTP, so git's own server program
// (git http-backend) is behind HTTPS at an address of this machine that is
// not the loopback. In kind that address is where the cluster's pods reach
// this machine, the gateway of kind's Docker network, and the port is one
// the chart lets the console's pod out to (E2E_GIT_ADDRESS, which
// hack/e2e-kind.sh sets). Its certificate and key are made for the run in a
// folder that is deleted at the end, and the test has the console trust
// the certificate with the repository (CR-16), as a person would.
import { execFileSync, spawn } from 'node:child_process'
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:https'
import type { AddressInfo } from 'node:net'
import { networkInterfaces, tmpdir } from 'node:os'
import { join } from 'node:path'

export interface LocalRepo {
  /** Its address, as it is typed in the console. */
  url: string
  /** The SHA-256 of its certificate, as 64 lower-case hex digits. */
  fingerprint: string
  close: () => Promise<void>
}

/** An IPv4 address of this machine that the console may read from: not the loopback and not link-local. */
function ownAddress(): string {
  for (const list of Object.values(networkInterfaces())) {
    for (const a of list ?? []) if (a.family === 'IPv4' && !a.internal && !a.address.startsWith('169.254.')) return a.address
  }
  throw new Error('this machine has no IPv4 address but the loopback, where the console reads no repository')
}

/** Where the server listens: E2E_GIT_ADDRESS (address:port), or a free port of this machine's own address. */
function listenAt(): { host: string; port: number } {
  const given = process.env.E2E_GIT_ADDRESS
  if (!given) return { host: ownAddress(), port: 0 }
  const parts = /^(\d+(?:\.\d+){3}):(\d+)$/.exec(given)
  if (!parts) throw new Error(`E2E_GIT_ADDRESS is ${given}, not an IPv4 address and a port`)
  return { host: parts[1]!, port: Number(parts[2]) }
}

/** Serves a repository named name with a small chart at chartPath, on the branch main, until close. */
export async function serveRepo(name: string, chartPath: string): Promise<LocalRepo> {
  const dir = mkdtempSync(join(tmpdir(), 'e2e-git-'))
  try {
    const { host, port } = listenAt()
    // Nothing of the person's own git settings is read, hooks and signing among them.
    const env = { PATH: process.env.PATH ?? '', HOME: dir, GIT_CONFIG_NOSYSTEM: '1' }
    const work = join(dir, 'work')
    const bare = join(dir, 'served', name)
    const git = (...args: string[]) => execFileSync('git', args, { env, stdio: ['ignore', 'pipe', 'pipe'] })
    mkdirSync(join(work, chartPath, 'templates'), { recursive: true })
    writeFileSync(join(work, chartPath, 'Chart.yaml'), 'apiVersion: v2\nname: e2e\nversion: 0.1.0\nappVersion: "1.0"\n')
    writeFileSync(join(work, chartPath, 'values.yaml'), 'replicaCount: 1\n')
    writeFileSync(join(work, chartPath, 'templates', 'configmap.yaml'), 'apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}-e2e\ndata:\n  replicas: {{ .Values.replicaCount | quote }}\n')
    git('init', '-q', '-b', 'main', work)
    git('-C', work, 'add', '.')
    git('-C', work, '-c', 'user.name=e2e', '-c', 'user.email=e2e@example.test', 'commit', '-q', '-m', 'A small chart')
    git('clone', '-q', '--bare', work, bare)

    const keyFile = join(dir, 'key.pem')
    const certFile = join(dir, 'cert.pem')
    execFileSync('openssl', ['req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '2', '-subj', '/CN=e2e-git', '-addext', `subjectAltName=IP:${host}`, '-keyout', keyFile, '-out', certFile], { env, stdio: 'ignore' })
    const printed = execFileSync('openssl', ['x509', '-in', certFile, '-noout', '-fingerprint', '-sha256'], { env, encoding: 'utf8' })
    const fingerprint = printed.split('=')[1]!.trim().replaceAll(':', '').toLowerCase()

    const server = createServer({ key: readFileSync(keyFile), cert: readFileSync(certFile) }, (req, res) => {
      const at = new URL(req.url ?? '/', 'https://repository')
      const backend = spawn('git', ['http-backend'], {
        env: {
          ...env,
          GIT_PROJECT_ROOT: join(dir, 'served'),
          GIT_HTTP_EXPORT_ALL: '1',
          PATH_INFO: at.pathname,
          QUERY_STRING: at.search.slice(1),
          REQUEST_METHOD: req.method ?? 'GET',
          CONTENT_TYPE: req.headers['content-type'] ?? '',
          ...(req.headers['content-length'] ? { CONTENT_LENGTH: req.headers['content-length'] } : {}),
          ...(req.headers['content-encoding'] ? { HTTP_CONTENT_ENCODING: String(req.headers['content-encoding']) } : {}),
          ...(req.headers['git-protocol'] ? { GIT_PROTOCOL: String(req.headers['git-protocol']) } : {}),
        },
        stdio: ['pipe', 'pipe', 'ignore'],
      })
      // A request cut short, by either side, ends the other.
      backend.stdin.on('error', () => undefined)
      backend.on('error', () => res.destroy())
      res.on('close', () => backend.kill())
      req.pipe(backend.stdin)
      // A CGI program's answer: headers, an empty line, then the body.
      const chunks: Buffer[] = []
      backend.stdout.on('data', (chunk: Buffer) => chunks.push(chunk))
      backend.on('close', () => {
        if (res.destroyed) return
        const out = Buffer.concat(chunks)
        const end = out.indexOf('\r\n\r\n')
        if (end < 0) {
          res.writeHead(500).end()
          return
        }
        let status = 200
        for (const line of out.subarray(0, end).toString('latin1').split('\r\n')) {
          const colon = line.indexOf(':')
          const key = line.slice(0, colon)
          const value = line.slice(colon + 1).trim()
          if (key.toLowerCase() === 'status') status = Number.parseInt(value, 10)
          else res.setHeader(key, value)
        }
        res.writeHead(status).end(out.subarray(end + 4))
      })
    })
    await new Promise<void>((resolve, reject) => {
      server.once('error', reject)
      server.listen(port, host, resolve)
    })
    return {
      url: `https://${host}:${(server.address() as AddressInfo).port}/${name}`,
      fingerprint,
      close: async () => {
        await new Promise<void>((resolve) => {
          server.close(() => resolve())
          server.closeAllConnections()
        })
        rmSync(dir, { recursive: true, force: true })
      },
    }
  } catch (e) {
    rmSync(dir, { recursive: true, force: true })
    throw e
  }
}
