import type { AlertState, Severity } from "./api"

export type AlertFilter = { severity: Severity | null; state: AlertState | null } // null = all

export type Route =
  | { page: "overview" | "temperature" | "settings" | "missing" }
  | ({ page: "alerts" } & AlertFilter)
  | { page: "drive"; id: string }

// parseRoute reads the fragment of the address. A session code (#code=) is no
// route and must not get here.
export function parseRoute(hash: string): Route {
  switch (hash) {
    case "":
    case "#":
    case "#/":
      return { page: "overview" }
    case "#/temperature":
      return { page: "temperature" }
    case "#/settings":
      return { page: "settings" }
  }
  if (/^#\/alerts(\?|$)/.test(hash)) {
    const query = new URLSearchParams(hash.slice("#/alerts".length))
    return {
      page: "alerts",
      severity: known(["info", "warning", "critical"], query.get("severity")),
      state: known(["open", "acknowledged", "resolved"], query.get("state")),
    }
  }
  const id = /^#\/drive\/([^/]+)$/.exec(hash)?.[1]
  if (id !== undefined) {
    try {
      return { page: "drive", id: decodeURIComponent(id) }
    } catch {
      // not valid percent-encoding
    }
  }
  return { page: "missing" }
}

// known returns value if it is one of values. Anyone can write an address.
function known<T extends string>(values: T[], value: string | null): T | null {
  return values.find((v) => v === value) ?? null
}

// alertsQuery is the part after the path, for the address and for the API.
export function alertsQuery({ severity, state, limit }: AlertFilter & { limit?: number }): string {
  const query = new URLSearchParams()
  if (severity !== null) query.set("severity", severity)
  if (state !== null) query.set("state", state)
  if (limit !== undefined) query.set("limit", String(limit))
  return query.size === 0 ? "" : `?${query}`
}

export function alertsHref(filter: AlertFilter): string {
  return `#/alerts${alertsQuery(filter)}`
}

export function driveHref(id: string): string {
  return `#/drive/${encodeURIComponent(id)}`
}

// drivePath is the address of a drive in the API.
export function drivePath(id: string): string {
  return `/api/drives/${encodeURIComponent(id)}`
}
