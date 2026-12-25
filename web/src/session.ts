import { disconnected, request, usualLimit, within } from "./request"

// The session key is kept per tab, so that reloading the page does not end it.
const storageKey = "sentinel-session"

declare global {
  interface Window {
    // Set by the desktop app. It returns a new code for POST /api/session, or null
    // when its account cannot read the token. It rejects when the service cannot be
    // reached or has not proven to be the real one.
    sentinelCode?: () => Promise<string | null>
  }
}

export function sessionKey(): string | null {
  return sessionStorage.getItem(storageKey)
}

let starting: Promise<boolean> | null = null // the exchange of start, while it runs

// start exchanges the code in the address, if there is one, for a session. The
// session before it is kept when that fails: it may still be valid.
export async function start(): Promise<void> {
  const code = new URLSearchParams(location.hash.slice(1)).get("code")
  if (code === null) return
  // Before anything else, so that the code is neither seen nor kept in the history.
  history.replaceState(null, "", location.pathname + location.search)
  const exchanged = exchange(code)
  starting = exchanged
  try {
    await exchanged
  } catch {
    // The next call finds out whether the service can be reached.
  } finally {
    if (starting === exchanged) starting = null
  }
}

let renewing: Promise<boolean> | null = null

// renew opens a new session with a code from the desktop app, or waits for the one
// that start is opening. In a browser there is no app. Calls made while it runs
// share its result. It throws an ApiError if the connection was lost.
export async function renew(): Promise<boolean> {
  renewing ??= renewOnce().finally(() => (renewing = null))
  return renewing
}

// serverVerified reports whether something secret may be sent. The app gives a code
// only after the service has proven to know the token, which another program on its
// port cannot. So the app is always asked: a session that start or renew is opening
// says nothing. A browser has no way to check, and there the answer is always yes.
export async function serverVerified(): Promise<boolean> {
  if (!window.sentinelCode) return true
  try {
    return await renewWithApp()
  } catch {
    return false
  }
}

async function renewOnce(): Promise<boolean> {
  let lost = false
  // start may have begun while the app was asked.
  for (const attempt of [() => starting, renewWithApp, () => starting]) {
    try {
      if (await attempt()) return true
    } catch {
      lost = true
    }
  }
  if (lost) throw disconnected() // also after a timeout: every request needs the session
  return false
}

async function renewWithApp(): Promise<boolean> {
  const ask = window.sentinelCode
  if (!ask) return false
  const code = await within(usualLimit, async () => {
    try {
      return await ask()
    } catch {
      throw disconnected()
    }
  })
  return code !== null && exchange(code)
}

async function exchange(code: string): Promise<boolean> {
  const { status, text } = await request("POST", "/api/session", null, { code }, usualLimit)
  if (status !== 200) return false
  let session: unknown
  try {
    session = (JSON.parse(text) as { session?: unknown } | null)?.session
  } catch {
    return false
  }
  if (typeof session !== "string" || session === "") return false
  sessionStorage.setItem(storageKey, session)
  return true
}
