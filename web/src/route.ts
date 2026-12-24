export type Route =
  | { page: "overview" | "temperature" | "alerts" | "settings" | "missing" }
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
    case "#/alerts":
      return { page: "alerts" }
    case "#/settings":
      return { page: "settings" }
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

export function driveHref(id: string): string {
  return `#/drive/${encodeURIComponent(id)}`
}

// drivePath is the address of a drive in the API.
export function drivePath(id: string): string {
  return `/api/drives/${encodeURIComponent(id)}`
}
