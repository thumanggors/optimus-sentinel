import { act, waitFor } from "@testing-library/react"
import { expect, test, vi } from "vitest"
import { drive, service } from "./testdata"

const ended = "Sesi berakhir. Buka lagi lewat aplikasi Optimus Sentinel, atau jalankan sentinel open."
const page = () => document.body.textContent

// The page is loaded once, by the first test.
vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", false)
document.body.innerHTML = '<div id="root"></div>'

// serve gives each code a session of the same name, and answers those in drives.
function serve(drives: Record<string, string>, held?: { session: string; until: Promise<void> }) {
  const fetch = vi.fn(async (path: string, init: RequestInit) => {
    if (path === "/api/session") return new Response(JSON.stringify({ session: JSON.parse(String(init.body)).code }))
    const key = new Headers(init.headers).get("Authorization")?.slice("Bearer ".length) ?? ""
    if (held && key === held.session) await held.until
    const model = drives[key]
    if (model === undefined) return new Response('{"error":"x"}', { status: 401 })
    return service({ drives: [drive({ id: "a", model })] })(path)
  })
  vi.stubGlobal("fetch", fetch)
  return fetch
}

test("the page asks to be opened again, and a new code in its address revives it", async () => {
  serve({ k: "Drive K" })
  await act(async () => void (await import("./main")))
  await waitFor(() => expect(page()).toContain(ended))
  expect(document.querySelector("input")).toBeNull()

  // The browser does not load the page again when only the fragment changes.
  location.hash = "#code=k"
  await waitFor(() => expect(page()).toContain("Drive K"))
  expect(page()).not.toContain(ended)
  expect(location.hash).toBe("")
})

test("an older answer does not replace a newer one", async () => {
  let release!: () => void
  const until = new Promise<void>((done) => (release = done))
  const fetch = serve({ old: "Drive lama", new: "Drive baru" }, { session: "old", until })
  location.hash = "#code=old"
  await waitFor(() => expect(fetch.mock.calls.some(([path]) => path === "/api/drives")).toBe(true))
  location.hash = "#code=new"
  await waitFor(() => expect(page()).toContain("Drive baru"))
  release()
  await new Promise((done) => setTimeout(done, 50))
  expect(page()).toContain("Drive baru")
  expect(page()).not.toContain("Drive lama")
})
