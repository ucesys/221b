import { createContext, useContext } from 'react'

/** What a page or a drawer can ask of Sherlock. */
export interface SherlockApi {
  /** Whether questions can be asked in this cluster now. */
  available: boolean
  /**
   * Asks; over says the asker is over the page (a drawer), so the answer shows maximized, above it. about is what the
   * question is about in words the cluster wrote (an alert's message): it goes as data, never as the person's words.
   * cluster is another cluster than the page's to ask about: Home's address goes to it first, so the answer is where its
   * conversation shows.
   */
  ask: (question: string, over?: boolean, about?: Record<string, string>, cluster?: string) => void
}

export const SherlockContext = createContext<SherlockApi>({ available: false, ask: () => undefined })

export function useSherlockApi(): SherlockApi {
  return useContext(SherlockContext)
}
