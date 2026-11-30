import { call } from './call'

/** What an option's value is (package options). */
export type OptionKind = 'bool' | 'int' | 'number' | 'text' | 'lines' | 'choice' | 'choices' | 'items'

export type OptionValue = boolean | number | string | string[] | Record<string, boolean>

export interface Option {
  id: string
  name: string
  description: string
  kind: OptionKind
  value: OptionValue
  default: OptionValue
  /** The value is another than the default. */
  changed: boolean
  min?: number
  max?: number
  unit?: string
  choices?: { value: string; label: string }[]
  /** What a save is made over; 0 is an option never changed. */
  version: number
  updatedBy?: string
  updatedAt?: string
  /** Why the saved value is not used; the default is. */
  problem?: string
}

/** Options saved and reset together, all or none. */
export interface OptionSet {
  id: string
  group: string
  name: string
  page?: string
  link?: string
  needs?: string
  warn?: string
  options: Option[]
}

export const fetchOptions = () => call<{ sets: OptionSet[] }>('/api/v1/admin/options')

/** Changes a set over the versions read: what is set, and what goes back to its default. */
export const saveOptions = (set: OptionSet, values: Record<string, OptionValue>, reset: string[]) =>
  call<{ sets: OptionSet[] }>(`/api/v1/admin/options/${encodeURIComponent(set.id)}`, {
    method: 'PUT',
    body: JSON.stringify({ values, reset, versions: Object.fromEntries(set.options.map((o) => [o.id, o.version])) }),
  })
