import { act, cleanup, render, screen, waitFor } from "@testing-library/react"
import { afterEach, beforeEach, expect, test, vi } from "vitest"
import { App } from "./App"
import { api, drive, service } from "./testdata"

beforeEach(() => {
  history.replaceState(null, "", "/")
  sessionStorage.clear()
  api({ drives: [drive({ id: "a" })] })
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const heading = () => screen.getByRole("heading", { level: 1 }).textContent
const go = (hash: string) =>
  act(async () => {
    location.hash = hash
    await new Promise((done) => setTimeout(done, 0))
  })

test("each route has its page, and its link is marked", async () => {
  render(<App />)
  await waitFor(() => expect(heading()).toBe("Ringkasan"))
  const seen: unknown[] = []
  for (const hash of ["#/temperature", "#/alerts", "#/settings", "#/drive/a%2Fb", "#/"]) {
    await go(hash)
    seen.push([heading(), document.querySelector('[aria-current="page"]')?.textContent])
    expect(document.activeElement).toBe(screen.getByRole("main"))
  }
  expect(seen).toEqual([
    ["Suhu", "Suhu"],
    ["Riwayat alert", "Riwayat alert"],
    ["Pengaturan", "Pengaturan"],
    ["Drive tidak ditemukan", undefined],
    ["Ringkasan", "Ringkasan"],
  ])
})

test.each(["#/nothing", "#/drive/", "#/drive/%E0%A4%A", "#/alerts/1", "#nothing"])("unknown route %s", async (hash) => {
  history.replaceState(null, "", `/${hash}`)
  render(<App />)
  await waitFor(() => expect(heading()).toBe("Halaman tidak ditemukan"))
  expect(screen.getByRole("link", { name: "Buka Ringkasan" }).getAttribute("href")).toBe("#/")
})

test("something is shown while the session is opened", async () => {
  history.replaceState(null, "", "/#code=abc")
  let release!: (r: Response) => void
  const usual = service({ drives: [] })
  vi.stubGlobal("fetch", (path: string) =>
    path === "/api/session" ? new Promise((done) => (release = done)) : usual(path),
  )
  render(<App />)
  expect(screen.getByRole("status").textContent).toBe("Memuat dashboard.")
  release(new Response('{"session":"k"}'))
  await waitFor(() => expect(heading()).toBe("Ringkasan"))
  expect(screen.queryByText("Memuat dashboard.")).toBeNull()
})

test("a new code on another page never shows as an unknown page", async () => {
  history.replaceState(null, "", "/#/alerts")
  render(<App />)
  await waitFor(() => expect(heading()).toBe("Riwayat alert"))
  let release!: () => void
  const fetch = api({ drives: [drive({ id: "a" })] })
  const usual = fetch.getMockImplementation()!
  fetch.mockImplementation(async (path) => {
    if (path !== "/api/session") return usual(path)
    await new Promise<void>((done) => (release = done))
    return new Response('{"session":"k"}')
  })
  await go("#code=abc")
  expect(heading()).toBe("Riwayat alert")
  release()
  await waitFor(() => expect(heading()).toBe("Ringkasan"))
  expect(location.hash).toBe("")
})
