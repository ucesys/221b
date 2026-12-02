// Whether an address is inside a list of CIDRs: the chart's
// networkPolicy.nodeCIDRs, outside which the console opens no SSH
// connection (owner-1). The server says the same of a connection that
// failed (nodessh's policyHint); here the page marks the node before.

/** An IPv4 or IPv6 address as its bytes (an IPv4-mapped IPv6 one as IPv4), or null when it is not one: a DNS name, say. */
export function addressBytes(s: string): number[] | null {
  const v4 = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(s)
  if (v4) {
    const b = v4.slice(1).map(Number)
    return b.every((n, i) => n <= 255 && String(n) === v4[i + 1]) ? b : null
  }
  if (!s.includes(':')) return null
  let text = s.replace(/%.*$/, '')
  // An IPv4 tail (::ffff:192.168.1.32) is its two groups.
  const tail = /:(\d{1,3}(?:\.\d{1,3}){3})$/.exec(text)
  if (tail) {
    const b = addressBytes(tail[1]!)
    if (!b) return null
    text = `${text.slice(0, -tail[1]!.length)}${((b[0]! << 8) | b[1]!).toString(16)}:${((b[2]! << 8) | b[3]!).toString(16)}`
  }
  const halves = text.split('::')
  if (halves.length > 2) return null
  const groups = (h: string) => (h === '' ? [] : h.split(':'))
  const head = groups(halves[0]!)
  const rest = halves.length === 2 ? groups(halves[1]!) : []
  const fill = 8 - head.length - rest.length
  if (halves.length === 1 ? fill !== 0 : fill < 1) return null
  const all = [...head, ...Array<string>(fill).fill('0'), ...rest]
  if (!all.every((g) => /^[0-9a-fA-F]{1,4}$/.test(g))) return null
  const bytes = all.flatMap((g) => {
    const n = parseInt(g, 16)
    return [n >> 8, n & 255]
  })
  const mapped = bytes.slice(0, 10).every((n) => n === 0) && bytes[10] === 255 && bytes[11] === 255
  return mapped ? bytes.slice(12) : bytes
}

/** Whether the address's bytes are inside a CIDR; null when the CIDR cannot be read. */
function inside(addr: number[], cidr: string): boolean | null {
  const [net, len, extra] = cidr.trim().split('/')
  const base = addressBytes(net ?? '')
  if (!base || extra !== undefined) return null
  const bits = len === undefined ? base.length * 8 : /^\d{1,3}$/.test(len) ? Number(len) : NaN
  if (!(bits >= 0 && bits <= base.length * 8)) return null
  if (base.length !== addr.length) return false
  for (let i = 0; i < bits; i++) {
    const m = 0x80 >> (i % 8)
    if ((base[i >> 3]! & m) !== (addr[i >> 3]! & m)) return false
  }
  return true
}

/**
 * What to add to networkPolicy.nodeCIDRs for an address outside it: the
 * address alone (192.168.1.32/32, fd00::7/128). Null when it is inside,
 * when nothing is listed (the chart then allows every address), when the
 * address is a name the page cannot resolve, or when a CIDR of the list
 * cannot be read, as nothing wrong should be said.
 */
export function outsideCIDRs(address: string, cidrs: readonly string[] | null | undefined): string | null {
  if (!cidrs?.length) return null
  const a = addressBytes(address.trim())
  if (!a) return null
  // Inside one, or one that cannot be read: nothing is said.
  if (cidrs.some((c) => inside(a, c) !== false)) return null
  // An IPv4-mapped address is named as IPv4, as the server names it.
  const shown = a.length === 4 ? a.join('.') : address.trim().replace(/%.*$/, '')
  return `${shown}/${a.length * 8}`
}
