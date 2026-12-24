import { act, waitFor } from "@testing-library/react"
import { expect, test, vi } from "vitest"

const ended = "Sesi berakhir. Buka lagi lewat aplikasi Optimus Sentinel, atau jalankan sentinel open."

// The page is loaded once, by the first test.
vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", false)
document.body.innerHTML = '<div id="root"></div>'

test("the page asks to be opened again, and a new code in its address revives it", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (path: string, init: RequestInit) => {
      if (path === "/api/session") return new Response('{"session":"k"}')
      return new Headers(init.headers).get("Authorization") === "Bearer k"
        ? new Response('{"drives":[{},{}]}')
        : new Response('{"error":"x"}', { status: 401 })
    }),
  )
  await act(async () => void (await import("./main")))
  await waitFor(() => expect(document.body.textContent).toBe(ended))
  expect(document.querySelector("input")).toBeNull()

  // The browser does not load the page again when only the fragment changes.
  location.hash = "#code=abc"
  await waitFor(() => expect(document.body.textContent).toBe("2 drive terdaftar."))
  expect(location.hash).toBe("")
})

test("an older answer does not replace a newer one", async () => {
  let release!: () => void
  const held = new Promise<void>((done) => (release = done))
  const fetch = vi.fn(async (path: string, init: RequestInit) => {
    if (path === "/api/session") return new Response(JSON.stringify({ session: JSON.parse(String(init.body)).code }))
    if (new Headers(init.headers).get("Authorization") === "Bearer new") return new Response('{"drives":[{},{},{}]}')
    await held
    return new Response('{"drives":[{}]}')
  })
  vi.stubGlobal("fetch", fetch)
  location.hash = "#code=old"
  await waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  location.hash = "#code=new"
  await waitFor(() => expect(document.body.textContent).toBe("3 drive terdaftar."))
  release()
  await new Promise((done) => setTimeout(done, 50))
  expect(document.body.textContent).toBe("3 drive terdaftar.")
})
