// Lookup tables keyed by names that come from a cluster or an address.
// A plain object literal inherits Object.prototype, so a ClusterRole named
// "constructor", a link to #/aiops/toString or a provisioner called
// "__proto__" found a function where a string was expected (web-lib#6).

/** The same table with no prototype: only its own keys are found, and `in` sees only them. */
export function dict<T>(entries: Record<string, T>): Readonly<Record<string, T>> {
  return Object.freeze(Object.assign(Object.create(null) as Record<string, T>, entries))
}
