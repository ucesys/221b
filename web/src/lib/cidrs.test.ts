import { describe, expect, it } from 'vitest'
import { addressBytes, outsideCIDRs } from './cidrs'

describe('an address and networkPolicy.nodeCIDRs (owner-1)', () => {
  it('names what to add for an address outside the list, and nothing inside it', () => {
    const cidrs = ['192.168.0.0/24', '10.0.0.0/8']
    expect(outsideCIDRs('192.168.1.32', cidrs)).toBe('192.168.1.32/32')
    expect(outsideCIDRs('192.168.0.32', cidrs)).toBeNull()
    expect(outsideCIDRs('10.200.3.4', cidrs)).toBeNull()
    // A CIDR with host bits is its network, as Kubernetes and the server read it; an address alone is itself.
    expect(outsideCIDRs('192.168.1.32', ['192.168.1.1/24'])).toBeNull()
    expect(outsideCIDRs('192.168.1.32', ['192.168.1.32'])).toBeNull()
    expect(outsideCIDRs('192.168.1.33', ['192.168.1.32'])).toBe('192.168.1.33/32')
    expect(outsideCIDRs('192.168.1.32', ['0.0.0.0/0'])).toBeNull()
  })

  it('says nothing with no list, for a name, or when a CIDR cannot be read', () => {
    expect(outsideCIDRs('192.168.1.32', [])).toBeNull()
    expect(outsideCIDRs('192.168.1.32', undefined)).toBeNull()
    expect(outsideCIDRs('backup.example', ['10.0.0.0/8'])).toBeNull()
    expect(outsideCIDRs('192.168.1.32', ['10.0.0.0/8', 'nodes'])).toBeNull()
    expect(outsideCIDRs('192.168.1.32', ['10.0.0.0/33'])).toBeNull()
  })

  it('reads IPv6, and an IPv4-mapped address as IPv4', () => {
    expect(outsideCIDRs('fd00::7', ['fd00::/8'])).toBeNull()
    expect(outsideCIDRs('fe80::7', ['fd00::/8'])).toBe('fe80::7/128')
    expect(outsideCIDRs('fd00::7', ['10.0.0.0/8'])).toBe('fd00::7/128')
    expect(outsideCIDRs('::ffff:192.168.1.32', ['10.0.0.0/8'])).toBe('192.168.1.32/32')
    expect(outsideCIDRs('::ffff:10.1.1.1', ['10.0.0.0/8'])).toBeNull()
    expect(addressBytes('2001:db8::1')).toEqual([0x20, 0x01, 0x0d, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1])
    expect(addressBytes('1:2:3:4:5:6:7:8')).toHaveLength(16)
    for (const bad of ['1:2:3:4:5:6:7', '1::2::3', '256.1.1.1', '01.1.1.1', '1.2.3', 'g::1', '']) expect(addressBytes(bad)).toBeNull()
  })
})
