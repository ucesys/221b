/** What the server leaves out of a row or a drawer, by the kinds the person may not list (check-21). */
export interface Cut {
  hidden?: string[]
}

/** Whether what is said of a kind is left out: then nothing may be said of it, that there is none least of all. */
export function hides(r: Cut | null | undefined, kind: string): boolean {
  return !!r?.hidden?.includes(kind)
}

/** Why it is: "Your role does not list pods here." */
export function hiddenText(kinds: string): string {
  return `Your role does not list ${kinds} here.`
}

/** What a table's export says of it. */
export const HIDDEN = 'hidden'
