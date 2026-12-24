import { act, waitFor } from "@testing-library/react"
import { beforeEach, expect, test, vi } from "vitest"

const ended = "Sesi berakhir. Buka lagi lewat aplikasi Optimus Sentinel, atau jalankan sentinel open."

beforeEach(() => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", false)
  document.body.innerHTML = '<div id="root"></div>'
})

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
  await waitFor(() => expect(document.body.textContent).toContain("2 drive"))
  expect(location.hash).toBe("")
})
