// Star 221B on GitHub (CU-21): whether the banner asks the person signed
// in, a SuperAdmin who has not said never, and its Never show again. The
// console never calls GitHub and keeps nothing about starring.
import { call } from './call'

export interface StarPrompt {
  show: boolean
  /** A key of the session (a hash of its ID): the banner closed under it shows again at the next sign-in. */
  session?: string
}

/** The repository the banner links to. */
export const REPO_URL = 'https://github.com/ucesys/221b'

export const fetchStarPrompt = () => call<StarPrompt>('/api/v1/star-prompt', {}, true)

/** Never show again: never for the person signed in, kept on the server; the other SuperAdmins are still asked. */
export const neverStarPrompt = () => call<StarPrompt>('/api/v1/star-prompt/never', { method: 'POST', body: '{}' })
