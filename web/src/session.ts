// The session key is kept per tab, so that reloading the page does not end it.
const storageKey = "sentinel-session"

declare global {
  interface Window {
    // Set by the desktop app. It returns a new code for POST /api/session.
    sentinelCode?: () => Promise<string>
  }
}

export function sessionKey(): string | null {
  return sessionStorage.getItem(storageKey)
}

// start exchanges the code in the address, if there is one, for a session. The
// session before it is kept when that fails: it may still be valid.
export async function start(): Promise<void> {
  const code = new URLSearchParams(location.hash.slice(1)).get("code")
  if (code === null) return
  // Before anything else, so that the code is neither seen nor kept in the history.
  history.replaceState(null, "", location.pathname + location.search)
  await exchange(code)
}

let renewing: Promise<boolean> | null = null

// renew opens a new session with a code from the desktop app. In a browser there is
// none. Calls made while it runs share its result.
export async function renew(): Promise<boolean> {
  renewing ??= renewOnce().finally(() => (renewing = null))
  return renewing
}

async function renewOnce(): Promise<boolean> {
  if (!window.sentinelCode) return false
  try {
    return await exchange(await window.sentinelCode())
  } catch {
    return false
  }
}

async function exchange(code: string): Promise<boolean> {
  try {
    const response = await fetch("/api/session", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ code }),
    })
    if (!response.ok) return false
    const { session } = (await response.json()) as { session?: unknown }
    if (typeof session !== "string" || session === "") return false
    sessionStorage.setItem(storageKey, session)
    return true
  } catch {
    return false
  }
}
