// What an RCA says for the next time (Phase 14 M4, MX-29): when the problem
// really began, and its root-cause category, one of twelve. The server
// keeps the same list (casework/rcafields.go) and refuses any other.
export const RCA_CATEGORIES: [string, string][] = [
  ['deployment', 'Deployment'],
  ['configuration', 'Configuration'],
  ['capacity', 'Capacity'],
  ['software-defect', 'Software defect'],
  ['node-or-hardware', 'Node or hardware'],
  ['network', 'Network'],
  ['storage', 'Storage'],
  ['dependency', 'Dependency'],
  ['access-or-certificate', 'Access or certificate'],
  ['platform', 'Platform'],
  ['operator-action', 'Operator action'],
  ['not-determined', 'Not determined'],
]

/** A category in words; its id when it is one this page does not know. */
export const categoryWords = (id: string | undefined): string => (id ? (RCA_CATEGORIES.find(([k]) => k === id)?.[1] ?? id) : '')
